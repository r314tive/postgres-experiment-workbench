package benchmarkaa

import (
	"bufio"
	"container/heap"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

const (
	maxAASourceClosureRoots       = 2 + 2*maxAAPlannedBlocks
	maxAASourceClosureFiles       = int64(25_000)
	maxAASourceClosureDirectories = int64(25_000)
	maxAASourceClosureEntries     = maxAASourceClosureFiles + maxAASourceClosureDirectories
	// Leave one MiB of the bundle scanner's path budget for the A/A protocol,
	// block, qualification, inventory, and parent-directory entries.
	maxAASourceClosurePathBytes = int64(3 << 20)
	maxAASourceClosureBytes     = int64(1 << 40)
	sourceSortChunkRecords      = 4096
	sourceMergeFanIn            = 32
	sourceFileMode              = uint32(0o644)
	sourceDirectoryMode         = uint32(0o755)
	sourceReadBatch             = 256
)

type sourceClosureRecord struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Mode   uint32 `json:"mode"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type sourceClosureScanner struct {
	sorter         *sourceRecordSorter
	files          int64
	directories    int64
	totalSizeBytes int64
	pathBytes      int64
}

func buildSourceClosure(artifactRoot string, armARef, armBRef SeriesRef, armA, armB benchmarkrun.Series) (SourceClosure, error) {
	roots, err := transitiveSourceRoots(armARef, armBRef, armA, armB)
	if err != nil {
		return SourceClosure{}, err
	}
	return scanSourceClosure(artifactRoot, roots)
}

// transitiveSourceRoots returns the two distinct arm series and every distinct
// linked trial run as one sorted artifact-root-relative set. The recorded
// source commitment is never trusted to discover its own roots.
func transitiveSourceRoots(armARef, armBRef SeriesRef, armA, armB benchmarkrun.Series) ([]string, error) {
	if armARef.Ref == armBRef.Ref {
		return nil, fmt.Errorf("A/A transitive source closure arm roots are not distinct")
	}
	roots := map[string]string{
		armARef.Ref: "arm_a series " + armARef.RunID,
		armBRef.Ref: "arm_b series " + armBRef.RunID,
	}
	linked := make(map[string]string)
	for _, series := range []benchmarkrun.Series{armA, armB} {
		for _, trial := range series.Trials {
			want := filepath.ToSlash(filepath.Join("runs", trial.RunID))
			if trial.RunRef != want || !benchmarkrun.ValidRunID(trial.RunID) || !validSourceClosurePath(trial.RunRef) {
				return nil, fmt.Errorf("A/A transitive source closure has non-canonical linked run %q", trial.RunRef)
			}
			if previous, exists := linked[trial.RunRef]; exists && previous != trial.RunID {
				return nil, fmt.Errorf("A/A transitive source closure linked run collision between %s and %s", previous, trial.RunID)
			}
			linked[trial.RunRef] = trial.RunID
			if len(linked)+2 > maxAASourceClosureRoots {
				return nil, fmt.Errorf("A/A transitive source closure root limit exceeded: %d", maxAASourceClosureRoots)
			}
		}
	}
	for reference, runID := range linked {
		if previous, exists := roots[reference]; exists {
			return nil, fmt.Errorf("A/A transitive source closure root collision between %s and linked run %s", previous, runID)
		}
		roots[reference] = "linked run " + runID
	}

	references := make([]string, 0, len(roots))
	for reference := range roots {
		if !validSourceClosurePath(reference) {
			return nil, fmt.Errorf("A/A transitive source closure root is not portable: %s", reference)
		}
		references = append(references, reference)
	}
	sort.Strings(references)
	for _, reference := range references {
		for ancestor := path.Dir(reference); ancestor != "." && ancestor != "/"; ancestor = path.Dir(ancestor) {
			if _, exists := roots[ancestor]; exists {
				return nil, fmt.Errorf("A/A transitive source closure roots overlap: %s and %s", ancestor, reference)
			}
		}
	}
	return references, nil
}

func scanSourceClosure(artifactRoot string, roots []string) (closure SourceClosure, returnErr error) {
	if len(roots) < 2 || len(roots) > maxAASourceClosureRoots {
		return SourceClosure{}, fmt.Errorf("A/A transitive source closure root count is outside 2..%d", maxAASourceClosureRoots)
	}
	root, err := filepath.Abs(artifactRoot)
	if err != nil {
		return SourceClosure{}, fmt.Errorf("resolve A/A transitive source root: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return SourceClosure{}, fmt.Errorf("resolve A/A transitive source root: %w", err)
	}
	sorter, err := newSourceRecordSorter()
	if err != nil {
		return SourceClosure{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, sorter.Close()) }()
	scanner := sourceClosureScanner{sorter: sorter}
	for _, reference := range roots {
		if !validSourceClosurePath(reference) {
			return SourceClosure{}, fmt.Errorf("A/A transitive source closure root is not portable: %s", reference)
		}
		resolved, err := safeExistingJoin(root, reference)
		if err != nil {
			return SourceClosure{}, fmt.Errorf("resolve A/A transitive source closure root %s: %w", reference, err)
		}
		if err := scanner.scanDirectory(resolved, reference); err != nil {
			return SourceClosure{}, fmt.Errorf("scan A/A transitive source closure root %s: %w", reference, err)
		}
	}
	treeDigest, err := sorter.Digest()
	if err != nil {
		return SourceClosure{}, err
	}
	closure = SourceClosure{
		SchemaVersion:  SourceClosureVersion,
		Scope:          SourceClosureScope,
		RootCount:      len(roots),
		FileCount:      scanner.files,
		DirectoryCount: scanner.directories,
		TotalSizeBytes: scanner.totalSizeBytes,
		TreeDigest:     treeDigest,
	}
	if issues := validateSourceClosure(closure); len(issues) != 0 {
		return SourceClosure{}, fmt.Errorf("invalid A/A transitive source closure: %s", strings.Join(issues, "; "))
	}
	return closure, nil
}

// scanDirectory uses bounded ReadDir batches. Entry records are externally
// sorted in bounded chunks, so neither a wide directory nor the maximum
// accepted schedule requires a full in-memory path inventory.
func (scanner *sourceClosureScanner) scanDirectory(directory, reference string) error {
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if !allowedLiveSourceDirectory(info) {
		return fmt.Errorf("unsafe source directory type or mode: %s", reference)
	}
	if scanner.directories >= maxAASourceClosureDirectories || scanner.files+scanner.directories >= maxAASourceClosureEntries {
		return fmt.Errorf("source closure directory or total entry limit exceeded")
	}
	if err := scanner.reservePath(reference); err != nil {
		return err
	}
	if err := scanner.sorter.Add(sourceClosureRecord{Path: reference, Kind: "directory", Mode: sourceDirectoryMode}); err != nil {
		return err
	}
	scanner.directories++

	handle, err := openAASourceNoFollow(directory)
	if err != nil {
		return err
	}
	opened, err := handle.Stat()
	if err != nil || !allowedLiveSourceDirectory(opened) || !os.SameFile(info, opened) {
		_ = handle.Close()
		return fmt.Errorf("source directory changed identity before reading: %s", reference)
	}
	for {
		entries, readErr := handle.ReadDir(sourceReadBatch)
		for _, entry := range entries {
			childReference := path.Join(reference, entry.Name())
			if !validSourceClosurePath(childReference) {
				_ = handle.Close()
				return fmt.Errorf("source path is not portable: %s", childReference)
			}
			childPath := filepath.Join(directory, entry.Name())
			childInfo, statErr := os.Lstat(childPath)
			if statErr != nil {
				_ = handle.Close()
				return statErr
			}
			if childInfo.IsDir() {
				if err := scanner.scanDirectory(childPath, childReference); err != nil {
					_ = handle.Close()
					return err
				}
				continue
			}
			if !allowedLiveSourceFile(childInfo) {
				_ = handle.Close()
				return fmt.Errorf("unsafe source file type, link count, or mode: %s", childReference)
			}
			if err := scanner.addFile(childPath, childReference, childInfo); err != nil {
				_ = handle.Close()
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = handle.Close()
			return readErr
		}
	}
	final, statErr := handle.Stat()
	closeErr := handle.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return err
	}
	if !allowedLiveSourceDirectory(final) || !os.SameFile(opened, final) || final.Mode() != opened.Mode() {
		return fmt.Errorf("source directory changed while reading: %s", reference)
	}
	return nil
}

func (scanner *sourceClosureScanner) addFile(filePath, reference string, expected os.FileInfo) error {
	if scanner.files >= maxAASourceClosureFiles || scanner.files+scanner.directories >= maxAASourceClosureEntries {
		return fmt.Errorf("source closure file or total entry limit exceeded")
	}
	if err := scanner.reservePath(reference); err != nil {
		return err
	}
	if expected.Size() < 0 || expected.Size() > maxAASourceClosureBytes-scanner.totalSizeBytes {
		return fmt.Errorf("source closure byte limit exceeded")
	}
	file, err := openAASourceNoFollow(filePath)
	if err != nil {
		return err
	}
	opened, err := file.Stat()
	if err != nil || !allowedLiveSourceFile(opened) || !os.SameFile(expected, opened) {
		_ = file.Close()
		return fmt.Errorf("source file changed identity before reading: %s", reference)
	}
	digest, size, digestErr := evidence.DigestReader(file)
	final, statErr := file.Stat()
	closeErr := file.Close()
	if err := errors.Join(digestErr, statErr, closeErr); err != nil {
		return err
	}
	if !allowedLiveSourceFile(final) || !os.SameFile(opened, final) || final.Mode() != opened.Mode() || final.Size() != opened.Size() || size != opened.Size() {
		return fmt.Errorf("source file changed while reading: %s", reference)
	}
	if err := scanner.sorter.Add(sourceClosureRecord{Path: reference, Kind: "file", Mode: sourceFileMode, Size: size, Digest: digest}); err != nil {
		return err
	}
	scanner.files++
	scanner.totalSizeBytes += size
	return nil
}

func (scanner *sourceClosureScanner) reservePath(reference string) error {
	size := int64(len(reference))
	if size == 0 || size > maxAASourceClosurePathBytes-scanner.pathBytes {
		return fmt.Errorf("source closure path-byte limit exceeded")
	}
	scanner.pathBytes += size
	return nil
}

func allowedLiveSourceFile(info os.FileInfo) bool {
	return info != nil && info.Mode().IsRegular() && !hasSpecialSourceBits(info.Mode()) && !fileHasMultipleLinks(info)
}

func allowedLiveSourceDirectory(info os.FileInfo) bool {
	return info != nil && info.IsDir() && !hasSpecialSourceBits(info.Mode())
}

func hasSpecialSourceBits(mode os.FileMode) bool {
	return mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0
}

func validSourceClosurePath(value string) bool {
	return value != "." && utf8.ValidString(value) && utf8.RuneCountInString(value) <= artifactbundle.MaxPathLength && !strings.Contains(value, "\\") && evidence.IsPortablePath(value) && path.Clean(value) == value
}

func validateSourceClosure(closure SourceClosure) []string {
	issues := []string{}
	if closure.SchemaVersion != SourceClosureVersion || closure.Scope != SourceClosureScope {
		issues = append(issues, "source closure schema version or scope is invalid")
	}
	if closure.RootCount < 2 || closure.RootCount > maxAASourceClosureRoots {
		issues = append(issues, "source closure root count is invalid")
	}
	if closure.FileCount < 1 || closure.DirectoryCount < int64(closure.RootCount) || closure.TotalSizeBytes < 0 {
		issues = append(issues, "source closure counts or total bytes are invalid")
	}
	if closure.FileCount > maxAASourceClosureFiles || closure.DirectoryCount > maxAASourceClosureDirectories || closure.FileCount+closure.DirectoryCount > maxAASourceClosureEntries {
		issues = append(issues, "source closure entry counts exceed their hard bounds")
	}
	if closure.TotalSizeBytes > maxAASourceClosureBytes {
		issues = append(issues, "source closure total bytes exceed the hard bound")
	}
	if !evidence.IsDigest(closure.TreeDigest) {
		issues = append(issues, "source closure tree digest is invalid")
	}
	return uniqueSorted(issues)
}

func compareSourceClosures(recorded, actual SourceClosure) []string {
	issues := validateSourceClosure(recorded)
	if len(issues) != 0 {
		return issues
	}
	if !reflect.DeepEqual(recorded, actual) {
		if recorded.RootCount != actual.RootCount {
			issues = append(issues, fmt.Sprintf("source closure root count drift: recorded %d actual %d", recorded.RootCount, actual.RootCount))
		}
		if recorded.FileCount != actual.FileCount {
			issues = append(issues, fmt.Sprintf("source closure file count drift: recorded %d actual %d", recorded.FileCount, actual.FileCount))
		}
		if recorded.DirectoryCount != actual.DirectoryCount {
			issues = append(issues, fmt.Sprintf("source closure directory count drift: recorded %d actual %d", recorded.DirectoryCount, actual.DirectoryCount))
		}
		if recorded.TotalSizeBytes != actual.TotalSizeBytes {
			issues = append(issues, fmt.Sprintf("source closure total byte drift: recorded %d actual %d", recorded.TotalSizeBytes, actual.TotalSizeBytes))
		}
		if recorded.TreeDigest != actual.TreeDigest {
			issues = append(issues, "source closure tree digest drift")
		}
		issues = append(issues, "source closure differs from the independently scanned transitive sources")
	}
	return uniqueSorted(issues)
}

// sourceRecordSorter writes bounded sorted chunks and performs bounded-fan-in
// merges. The digest is independent of filesystem enumeration order without
// retaining the full transitive inventory in RAM or result.json.
type sourceRecordSorter struct {
	dir      string
	buffer   []sourceClosureRecord
	chunks   []string
	sequence int
}

func newSourceRecordSorter() (*sourceRecordSorter, error) {
	directory, err := os.MkdirTemp("", ".pgworkbench-aa-source-closure-*")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		_ = os.RemoveAll(directory)
		return nil, err
	}
	return &sourceRecordSorter{dir: directory, buffer: make([]sourceClosureRecord, 0, sourceSortChunkRecords), chunks: []string{}}, nil
}

func (sorter *sourceRecordSorter) Close() error {
	if sorter == nil || sorter.dir == "" {
		return nil
	}
	directory := sorter.dir
	sorter.dir = ""
	return os.RemoveAll(directory)
}

func (sorter *sourceRecordSorter) Add(record sourceClosureRecord) error {
	if !validSourceClosurePath(record.Path) || record.Kind != "file" && record.Kind != "directory" {
		return fmt.Errorf("invalid A/A source closure record: %s", record.Path)
	}
	sorter.buffer = append(sorter.buffer, record)
	if len(sorter.buffer) == cap(sorter.buffer) {
		return sorter.flush()
	}
	return nil
}

func (sorter *sourceRecordSorter) flush() error {
	if len(sorter.buffer) == 0 {
		return nil
	}
	sort.Slice(sorter.buffer, func(left, right int) bool { return sorter.buffer[left].Path < sorter.buffer[right].Path })
	for index := 1; index < len(sorter.buffer); index++ {
		if sorter.buffer[index].Path == sorter.buffer[index-1].Path {
			return fmt.Errorf("duplicate A/A source closure path: %s", sorter.buffer[index].Path)
		}
	}
	chunk, err := sorter.newChunkPath()
	if err != nil {
		return err
	}
	if err := writeSourceChunk(chunk, sorter.buffer); err != nil {
		return err
	}
	sorter.chunks = append(sorter.chunks, chunk)
	sorter.buffer = sorter.buffer[:0]
	return nil
}

func (sorter *sourceRecordSorter) Digest() (string, error) {
	if err := sorter.flush(); err != nil {
		return "", err
	}
	if len(sorter.chunks) == 0 {
		return "", fmt.Errorf("A/A source closure has no records")
	}
	for len(sorter.chunks) > 1 {
		outputs := make([]string, 0, (len(sorter.chunks)+sourceMergeFanIn-1)/sourceMergeFanIn)
		for start := 0; start < len(sorter.chunks); start += sourceMergeFanIn {
			finish := min(start+sourceMergeFanIn, len(sorter.chunks))
			output, err := sorter.newChunkPath()
			if err != nil {
				return "", err
			}
			if err := mergeSourceChunks(sorter.chunks[start:finish], output); err != nil {
				return "", err
			}
			for _, input := range sorter.chunks[start:finish] {
				if err := os.Remove(input); err != nil {
					return "", err
				}
			}
			outputs = append(outputs, output)
		}
		sorter.chunks = outputs
	}
	file, err := os.Open(sorter.chunks[0])
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, headerErr := fmt.Fprintf(hash, "%s\n%s\n", SourceClosureVersion, SourceClosureScope)
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if err := errors.Join(headerErr, copyErr, closeErr); err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", hash.Sum(nil)), nil
}

func (sorter *sourceRecordSorter) newChunkPath() (string, error) {
	if sorter.sequence == math.MaxInt {
		return "", fmt.Errorf("A/A source closure chunk sequence overflow")
	}
	path := filepath.Join(sorter.dir, fmt.Sprintf("chunk-%09d.jsonl", sorter.sequence))
	sorter.sequence++
	return path, nil
}

func writeSourceChunk(path string, records []sourceClosureRecord) (returnErr error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			return err
		}
	}
	return file.Sync()
}

type sourceChunkCursor struct {
	record  sourceClosureRecord
	decoder *json.Decoder
	file    *os.File
}

type sourceCursorHeap []*sourceChunkCursor

func (items sourceCursorHeap) Len() int           { return len(items) }
func (items sourceCursorHeap) Less(i, j int) bool { return items[i].record.Path < items[j].record.Path }
func (items sourceCursorHeap) Swap(i, j int)      { items[i], items[j] = items[j], items[i] }
func (items *sourceCursorHeap) Push(value any)    { *items = append(*items, value.(*sourceChunkCursor)) }
func (items *sourceCursorHeap) Pop() any {
	old := *items
	last := old[len(old)-1]
	*items = old[:len(old)-1]
	return last
}

func mergeSourceChunks(inputs []string, output string) (returnErr error) {
	outputFile, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, outputFile.Close()) }()
	writer := bufio.NewWriterSize(outputFile, 64<<10)
	encoder := json.NewEncoder(writer)
	cursors := sourceCursorHeap{}
	opened := []*os.File{}
	defer func() {
		for _, file := range opened {
			returnErr = errors.Join(returnErr, file.Close())
		}
	}()
	for _, input := range inputs {
		file, err := os.Open(input)
		if err != nil {
			return err
		}
		opened = append(opened, file)
		cursor := &sourceChunkCursor{decoder: json.NewDecoder(bufio.NewReaderSize(file, 64<<10)), file: file}
		if err := cursor.decoder.Decode(&cursor.record); err != nil {
			return err
		}
		heap.Push(&cursors, cursor)
	}
	previous := ""
	for cursors.Len() > 0 {
		cursor := heap.Pop(&cursors).(*sourceChunkCursor)
		if cursor.record.Path == previous {
			return fmt.Errorf("duplicate A/A source closure path: %s", cursor.record.Path)
		}
		previous = cursor.record.Path
		if err := encoder.Encode(cursor.record); err != nil {
			return err
		}
		var next sourceClosureRecord
		if err := cursor.decoder.Decode(&next); err == nil {
			cursor.record = next
			heap.Push(&cursors, cursor)
		} else if !errors.Is(err, io.EOF) {
			return err
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	return outputFile.Sync()
}
