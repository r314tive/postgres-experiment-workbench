// Package artifactbundle provides filesystem primitives for deterministic,
// relocatable evidence bundles. It owns no artifact schema or domain identity.
package artifactbundle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
)

const (
	FileMode       = uint32(0o644)
	DirectoryMode  = os.FileMode(0o755)
	MaxFiles       = 26_000
	MaxDirectories = 26_000
	MaxEntries     = MaxFiles + MaxDirectories
	MaxPathBytes   = int64(4 << 20)
	// MaxPathLength is measured in Unicode code points, matching JSON Schema
	// maxLength. MaxPathBytes independently bounds allocation and I/O cost.
	MaxPathLength        = 4096
	MaxTotalBytes        = int64(2 << 40)
	MaxExcludedRootBytes = int64(16 << 20)
	scanReadBatch        = 256
)

// File binds the portable path, exact bytes, and normalized mode of one file.
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
	Mode   uint32 `json:"mode"`
}

// Directory binds one portable directory path and its normalized mode.
type Directory struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
}

// Snapshot is the exact regular-file and directory set below a bundle root.
// The root itself is not included in Directories.
type Snapshot struct {
	Files       []File      `json:"files"`
	Directories []Directory `json:"directories"`
}

type scanBudget struct {
	files       int
	directories int
	pathBytes   int64
	totalBytes  int64
}

// CopyTree copies one real directory into a new destination. Source modes are
// not retained: every copied file becomes 0644 and every copied directory
// becomes 0755. Unsafe source entries and output paths inside source are
// rejected. A failed copy removes only paths reserved by this call.
func CopyTree(source, destination string) (returnErr error) {
	sourceRoot, err := canonicalSourceDirectory(source)
	if err != nil {
		return err
	}
	if err := inspectSourceDirectory(sourceRoot, "."); err != nil {
		return err
	}

	destinationRoot, createdParents, err := prepareDestinationRoot(sourceRoot, destination)
	if err != nil {
		return err
	}
	owned := true
	defer func() {
		if !owned {
			return
		}
		cleanupErr := os.RemoveAll(destinationRoot)
		for index := len(createdParents) - 1; index >= 0; index-- {
			if removeErr := os.Remove(createdParents[index]); removeErr != nil && !os.IsNotExist(removeErr) {
				cleanupErr = errors.Join(cleanupErr, removeErr)
			}
		}
		if cleanupErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("clean failed artifact bundle copy: %w", cleanupErr))
		}
	}()

	err = copyBundleDirectory(sourceRoot, destinationRoot, "", &scanBudget{})
	if err != nil {
		return err
	}
	owned = false
	return nil
}

// copyBundleDirectory mirrors a source tree through bounded ReadDir batches.
// It applies the same population, path, and byte ceilings as Scan before
// growing the destination tree.
func copyBundleDirectory(source, destination, reference string, budget *scanBudget) error {
	before, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 || hasSpecialBits(before.Mode()) {
		return fmt.Errorf("artifact bundle source directory is unsafe: %s", reference)
	}
	handle, err := openReadOnlyNoFollow(source)
	if err != nil {
		return err
	}
	opened, err := handle.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(before, opened) {
		_ = handle.Close()
		return fmt.Errorf("artifact bundle source directory changed identity before reading: %s", reference)
	}
	for {
		entries, readErr := handle.ReadDir(scanReadBatch)
		for _, entry := range entries {
			childReference := entry.Name()
			if reference != "" {
				childReference = path.Join(reference, entry.Name())
			}
			sourcePath := filepath.Join(source, entry.Name())
			destinationPath := filepath.Join(destination, entry.Name())
			info, statErr := os.Lstat(sourcePath)
			if statErr != nil {
				_ = handle.Close()
				return statErr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle source contains symlink: %s", childReference)
			}
			if hasSpecialBits(info.Mode()) {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle source contains special mode bits: %s", childReference)
			}
			if info.IsDir() {
				if err := budget.addDirectory(childReference); err != nil {
					_ = handle.Close()
					return err
				}
				if err := os.Mkdir(destinationPath, DirectoryMode); err != nil {
					_ = handle.Close()
					return err
				}
				if err := os.Chmod(destinationPath, DirectoryMode); err != nil {
					_ = handle.Close()
					return err
				}
				if err := copyBundleDirectory(sourcePath, destinationPath, childReference, budget); err != nil {
					_ = handle.Close()
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle source contains non-regular file: %s", childReference)
			}
			if fileHasMultipleLinks(info) {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle source contains hardlinked file: %s", childReference)
			}
			if err := budget.addFile(childReference, info.Size()); err != nil {
				_ = handle.Close()
				return err
			}
			if err := copyRegularFile(sourcePath, destinationPath, info, strictSource); err != nil {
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
	after, statErr := handle.Stat()
	closeErr := handle.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return err
	}
	if !after.IsDir() || !os.SameFile(opened, after) || after.Mode() != opened.Mode() {
		return fmt.Errorf("artifact bundle source directory changed while reading: %s", reference)
	}
	return nil
}

// Scan inventories a normalized bundle tree. excludedRootName, when non-empty,
// names exactly one file directly below root that is validated but omitted
// from Files (normally the inventory document itself).
func Scan(root, excludedRootName string) (Snapshot, error) {
	if err := validateExcludedRootName(excludedRootName); err != nil {
		return Snapshot{}, err
	}
	rootPath, err := canonicalScanDirectory(root)
	if err != nil {
		return Snapshot{}, err
	}

	snapshot := Snapshot{Files: []File{}, Directories: []Directory{}}
	budget := scanBudget{}
	if err := scanBundleDirectory(rootPath, "", excludedRootName, &snapshot, &budget); err != nil {
		return Snapshot{}, err
	}
	sort.Slice(snapshot.Files, func(left, right int) bool { return snapshot.Files[left].Path < snapshot.Files[right].Path })
	sort.Slice(snapshot.Directories, func(left, right int) bool {
		return snapshot.Directories[left].Path < snapshot.Directories[right].Path
	})
	return snapshot, nil
}

// scanBundleDirectory reads bounded batches so a wide attacker-controlled
// directory cannot allocate an unbounded entry slice before limits apply.
func scanBundleDirectory(directory, reference, excludedRootName string, snapshot *Snapshot, budget *scanBudget) error {
	before, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 || hasSpecialBits(before.Mode()) {
		return fmt.Errorf("artifact bundle contains unsafe directory: %s", reference)
	}
	if reference != "" && before.Mode() != os.ModeDir|DirectoryMode {
		return fmt.Errorf("artifact bundle directory mode is not 0755: %s", reference)
	}
	handle, err := openReadOnlyNoFollow(directory)
	if err != nil {
		return err
	}
	opened, err := handle.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(before, opened) {
		_ = handle.Close()
		return fmt.Errorf("artifact bundle directory changed identity before reading: %s", reference)
	}
	for {
		entries, readErr := handle.ReadDir(scanReadBatch)
		for _, entry := range entries {
			childReference := entry.Name()
			if reference != "" {
				childReference = path.Join(reference, entry.Name())
			}
			childPath := filepath.Join(directory, entry.Name())
			info, statErr := os.Lstat(childPath)
			if statErr != nil {
				_ = handle.Close()
				return statErr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle contains symlink: %s", childReference)
			}
			if hasSpecialBits(info.Mode()) {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle contains special mode bits: %s", childReference)
			}
			if info.IsDir() {
				if err := budget.addDirectory(childReference); err != nil {
					_ = handle.Close()
					return err
				}
				snapshot.Directories = append(snapshot.Directories, Directory{Path: childReference, Mode: uint32(DirectoryMode)})
				if err := scanBundleDirectory(childPath, childReference, excludedRootName, snapshot, budget); err != nil {
					_ = handle.Close()
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle contains non-regular file: %s", childReference)
			}
			if info.Mode() != os.FileMode(FileMode) {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle file mode is not 0644: %s", childReference)
			}
			if fileHasMultipleLinks(info) {
				_ = handle.Close()
				return fmt.Errorf("artifact bundle contains hardlinked file: %s", childReference)
			}
			excluded := childReference == excludedRootName
			if excluded {
				if info.Size() < 0 || info.Size() > MaxExcludedRootBytes {
					_ = handle.Close()
					return fmt.Errorf("excluded artifact bundle inventory exceeds its byte limit")
				}
			} else if err := budget.addFile(childReference, info.Size()); err != nil {
				_ = handle.Close()
				return err
			}
			digest, size, err := digestStableFile(childPath, info)
			if err != nil {
				_ = handle.Close()
				return fmt.Errorf("inventory artifact bundle file %s: %w", childReference, err)
			}
			if !excluded {
				snapshot.Files = append(snapshot.Files, File{Path: childReference, Size: size, Digest: digest, Mode: FileMode})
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
	after, statErr := handle.Stat()
	closeErr := handle.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return err
	}
	if !after.IsDir() || !os.SameFile(opened, after) || after.Mode() != opened.Mode() {
		return fmt.Errorf("artifact bundle directory changed while reading: %s", reference)
	}
	return nil
}

func (budget *scanBudget) addDirectory(reference string) error {
	if budget.directories >= MaxDirectories || budget.files+budget.directories >= MaxEntries {
		return fmt.Errorf("artifact bundle directory or total entry limit exceeded")
	}
	if err := budget.addPath(reference); err != nil {
		return err
	}
	budget.directories++
	return nil
}

func (budget *scanBudget) addFile(reference string, size int64) error {
	if budget.files >= MaxFiles || budget.files+budget.directories >= MaxEntries {
		return fmt.Errorf("artifact bundle file or total entry limit exceeded")
	}
	if size < 0 || size > MaxTotalBytes-budget.totalBytes {
		return fmt.Errorf("artifact bundle byte limit exceeded")
	}
	if err := budget.addPath(reference); err != nil {
		return err
	}
	budget.files++
	budget.totalBytes += size
	return nil
}

func (budget *scanBudget) addPath(reference string) error {
	if !utf8.ValidString(reference) || !evidence.IsPortablePath(reference) {
		return fmt.Errorf("artifact bundle path is not portable: %s", reference)
	}
	if utf8.RuneCountInString(reference) > MaxPathLength || int64(len(reference)) > MaxPathBytes-budget.pathBytes {
		return fmt.Errorf("artifact bundle path limit exceeded: %s", reference)
	}
	budget.pathBytes += int64(len(reference))
	return nil
}

// TreeDigest returns a deterministic digest of the canonical sorted file and
// directory sets. Input order is not significant; duplicate, colliding,
// incomplete, or invalid entries are rejected.
func TreeDigest(snapshot Snapshot) (string, error) {
	if issues, bounded := validateSnapshotBounds(snapshot); !bounded {
		return "", fmt.Errorf("invalid artifact bundle tree: %s", strings.Join(issues, "; "))
	}
	canonical := Snapshot{
		Files:       append([]File{}, snapshot.Files...),
		Directories: append([]Directory{}, snapshot.Directories...),
	}
	sort.Slice(canonical.Files, func(left, right int) bool {
		return canonical.Files[left].Path < canonical.Files[right].Path
	})
	sort.Slice(canonical.Directories, func(left, right int) bool {
		return canonical.Directories[left].Path < canonical.Directories[right].Path
	})
	if issues := validateSnapshot(canonical, false); len(issues) != 0 {
		return "", fmt.Errorf("invalid artifact bundle tree: %s", strings.Join(issues, "; "))
	}
	content, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

// Compare checks a recorded inventory against a scanned tree, including empty
// directories. Returned issues are sorted and unique.
func Compare(recorded Snapshot, actual Snapshot) []string {
	recordedBounds, recordedBounded := validateSnapshotBounds(recorded)
	actualBounds, actualBounded := validateSnapshotBounds(actual)
	if !recordedBounded || !actualBounded {
		issues := append([]string{}, recordedBounds...)
		for _, issue := range actualBounds {
			issues = append(issues, "actual "+issue)
		}
		return uniqueSorted(issues)
	}
	issues := validateSnapshot(recorded, true)
	for _, issue := range validateSnapshot(actual, true) {
		issues = append(issues, "actual "+issue)
	}

	if len(recorded.Files) != len(actual.Files) {
		issues = append(issues, fmt.Sprintf("artifact bundle file count mismatch: recorded %d actual %d", len(recorded.Files), len(actual.Files)))
	}
	recordedByPath := make(map[string]File, len(recorded.Files))
	for _, file := range recorded.Files {
		if _, exists := recordedByPath[file.Path]; !exists {
			recordedByPath[file.Path] = file
		}
	}
	for _, file := range actual.Files {
		want, exists := recordedByPath[file.Path]
		if !exists {
			issues = append(issues, "artifact bundle inventory is missing file: "+file.Path)
			continue
		}
		if want.Mode != file.Mode {
			issues = append(issues, "artifact bundle file mode mismatch: "+file.Path)
		}
		if want.Size != file.Size {
			issues = append(issues, "artifact bundle file size mismatch: "+file.Path)
		}
		if want.Digest != file.Digest {
			issues = append(issues, "artifact bundle file digest mismatch: "+file.Path)
		}
		delete(recordedByPath, file.Path)
	}
	for missing := range recordedByPath {
		issues = append(issues, "artifact bundle inventory references missing file: "+missing)
	}

	if len(recorded.Directories) != len(actual.Directories) {
		issues = append(issues, fmt.Sprintf("artifact bundle directory count mismatch: recorded %d actual %d", len(recorded.Directories), len(actual.Directories)))
	}
	wantDirectories := make(map[string]Directory, len(recorded.Directories))
	for _, directory := range recorded.Directories {
		if _, exists := wantDirectories[directory.Path]; !exists {
			wantDirectories[directory.Path] = directory
		}
	}
	for _, directory := range actual.Directories {
		want, exists := wantDirectories[directory.Path]
		if !exists {
			issues = append(issues, "artifact bundle inventory is missing directory: "+directory.Path)
			continue
		}
		if want.Mode != directory.Mode {
			issues = append(issues, "artifact bundle directory mode mismatch: "+directory.Path)
		}
		delete(wantDirectories, directory.Path)
	}
	for missing := range wantDirectories {
		issues = append(issues, "artifact bundle inventory references missing directory: "+missing)
	}
	return uniqueSorted(issues)
}

func canonicalSourceDirectory(source string) (string, error) {
	absolute, err := filepath.Abs(source)
	if err != nil {
		return "", fmt.Errorf("resolve artifact bundle source: %w", err)
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return "", fmt.Errorf("inspect artifact bundle source: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("artifact bundle source must be a real directory")
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", fmt.Errorf("resolve artifact bundle source: %w", err)
	}
	return resolved, nil
}

func canonicalScanDirectory(root string) (string, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve artifact bundle root: %w", err)
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return "", fmt.Errorf("inspect artifact bundle root: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || hasSpecialBits(info.Mode()) {
		return "", fmt.Errorf("artifact bundle root must be a real directory without special mode bits")
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", fmt.Errorf("resolve artifact bundle root: %w", err)
	}
	return resolved, nil
}

func inspectSourceDirectory(source, reference string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || hasSpecialBits(info.Mode()) {
		return fmt.Errorf("artifact bundle source directory is unsafe: %s", reference)
	}
	return nil
}

func prepareDestinationRoot(sourceRoot, destination string) (string, []string, error) {
	resolved, err := pathguard.ResolveOutputOutside(sourceRoot, destination)
	if err != nil {
		return "", nil, fmt.Errorf("resolve artifact bundle destination: %w", err)
	}
	if _, err := os.Lstat(resolved); err == nil {
		return "", nil, fmt.Errorf("artifact bundle destination already exists: %w: %s", pathguard.ErrOutputExists, resolved)
	} else if !os.IsNotExist(err) {
		return "", nil, fmt.Errorf("inspect artifact bundle destination: %w", err)
	}

	parent := filepath.Dir(resolved)
	cursor := parent
	missing := []string{}
	for {
		info, statErr := os.Lstat(cursor)
		if statErr == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || hasSpecialBits(info.Mode()) {
				return "", nil, fmt.Errorf("artifact bundle destination ancestor is unsafe: %s", cursor)
			}
			break
		}
		if !os.IsNotExist(statErr) {
			return "", nil, statErr
		}
		missing = append(missing, filepath.Base(cursor))
		next := filepath.Dir(cursor)
		if next == cursor {
			return "", nil, fmt.Errorf("artifact bundle destination has no existing directory ancestor")
		}
		cursor = next
	}

	created := []string{}
	cleanup := func() {
		for index := len(created) - 1; index >= 0; index-- {
			_ = os.Remove(created[index])
		}
	}
	for index := len(missing) - 1; index >= 0; index-- {
		cursor = filepath.Join(cursor, missing[index])
		if err := os.Mkdir(cursor, DirectoryMode); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("create artifact bundle destination parent: %w", err)
		}
		if err := os.Chmod(cursor, DirectoryMode); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("normalize artifact bundle destination parent: %w", err)
		}
		created = append(created, cursor)
	}
	if err := os.Mkdir(resolved, DirectoryMode); err != nil {
		cleanup()
		if os.IsExist(err) {
			return "", nil, fmt.Errorf("artifact bundle destination already exists: %w: %s", pathguard.ErrOutputExists, resolved)
		}
		return "", nil, fmt.Errorf("create artifact bundle destination: %w", err)
	}
	if err := os.Chmod(resolved, DirectoryMode); err != nil {
		_ = os.Remove(resolved)
		cleanup()
		return "", nil, fmt.Errorf("normalize artifact bundle destination: %w", err)
	}
	return resolved, created, nil
}

type sourcePolicy uint8

const (
	strictSource sourcePolicy = iota
	benchmarkSource
)

func copyRegularFile(source, destination string, expected os.FileInfo, policy sourcePolicy) error {
	input, err := openReadOnlyNoFollow(source)
	if err != nil {
		return err
	}
	openedInfo, err := input.Stat()
	if err != nil {
		_ = input.Close()
		return err
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(expected, openedInfo) ||
		policy == strictSource && (hasSpecialBits(openedInfo.Mode()) || fileHasMultipleLinks(openedInfo)) {
		_ = input.Close()
		return fmt.Errorf("artifact bundle source file changed identity: %s", source)
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(FileMode))
	if err != nil {
		_ = input.Close()
		return err
	}
	_, copyErr := io.Copy(output, input)
	chmodErr := output.Chmod(os.FileMode(FileMode))
	inputCloseErr := input.Close()
	outputCloseErr := output.Close()
	if err := errors.Join(copyErr, chmodErr, inputCloseErr, outputCloseErr); err != nil {
		return err
	}
	finalInfo, err := os.Lstat(destination)
	if err != nil || finalInfo.Mode() != os.FileMode(FileMode) || finalInfo.Size() != openedInfo.Size() || fileHasMultipleLinks(finalInfo) {
		return fmt.Errorf("copied artifact bundle file failed final identity check: %s", destination)
	}
	return nil
}

func digestStableFile(filePath string, expected os.FileInfo) (string, int64, error) {
	file, err := openReadOnlyNoFollow(filePath)
	if err != nil {
		return "", 0, err
	}
	openedInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return "", 0, err
	}
	if !openedInfo.Mode().IsRegular() || openedInfo.Mode() != os.FileMode(FileMode) || fileHasMultipleLinks(openedInfo) || !os.SameFile(expected, openedInfo) {
		_ = file.Close()
		return "", 0, fmt.Errorf("file changed identity before reading")
	}
	digest, size, readErr := evidence.DigestReader(file)
	finalInfo, statErr := file.Stat()
	closeErr := file.Close()
	if err := errors.Join(readErr, statErr, closeErr); err != nil {
		return "", 0, err
	}
	if !os.SameFile(openedInfo, finalInfo) || finalInfo.Size() != openedInfo.Size() || size != openedInfo.Size() || finalInfo.Mode() != openedInfo.Mode() || fileHasMultipleLinks(finalInfo) {
		return "", 0, fmt.Errorf("file changed while reading")
	}
	return digest, size, nil
}

func validateExcludedRootName(name string) error {
	if name == "" {
		return nil
	}
	if filepath.Base(name) != name || filepath.ToSlash(name) != name || !evidence.IsPortablePath(name) {
		return fmt.Errorf("excluded artifact bundle inventory name must be one portable root filename")
	}
	return nil
}

func hasSpecialBits(mode os.FileMode) bool {
	return mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0
}

func validateFiles(files []File, requireSorted bool) []string {
	issues := []string{}
	if requireSorted && !sort.SliceIsSorted(files, func(left, right int) bool { return files[left].Path < files[right].Path }) {
		issues = append(issues, "artifact bundle inventory is not sorted")
	}
	seen := make(map[string]struct{}, len(files))
	for _, file := range files {
		if !evidence.IsPortablePath(file.Path) || file.Size < 0 || !evidence.IsDigest(file.Digest) || file.Mode != FileMode {
			issues = append(issues, "artifact bundle inventory contains invalid file: "+file.Path)
		}
		if _, exists := seen[file.Path]; exists {
			issues = append(issues, "artifact bundle inventory contains duplicate path: "+file.Path)
		}
		seen[file.Path] = struct{}{}
	}
	for filePath := range seen {
		for parent := path.Dir(filePath); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if _, collision := seen[parent]; collision {
				issues = append(issues, "artifact bundle inventory has file/directory collision: "+parent)
				break
			}
		}
	}
	return uniqueSorted(issues)
}

func validateDirectories(directories []Directory, requireSorted bool) []string {
	issues := []string{}
	if requireSorted && !sort.SliceIsSorted(directories, func(left, right int) bool {
		return directories[left].Path < directories[right].Path
	}) {
		issues = append(issues, "artifact bundle directory inventory is not sorted")
	}
	seen := make(map[string]struct{}, len(directories))
	for _, directory := range directories {
		if !evidence.IsPortablePath(directory.Path) || directory.Mode != uint32(DirectoryMode) {
			issues = append(issues, "artifact bundle inventory contains invalid directory: "+directory.Path)
		}
		if _, exists := seen[directory.Path]; exists {
			issues = append(issues, "artifact bundle inventory contains duplicate directory: "+directory.Path)
		}
		seen[directory.Path] = struct{}{}
	}
	return uniqueSorted(issues)
}

func validateSnapshot(snapshot Snapshot, requireSorted bool) []string {
	issues, bounded := validateSnapshotBounds(snapshot)
	if !bounded {
		return uniqueSorted(issues)
	}
	issues = append(issues, validateFiles(snapshot.Files, requireSorted)...)
	issues = append(issues, validateDirectories(snapshot.Directories, requireSorted)...)

	files := make(map[string]struct{}, len(snapshot.Files))
	for _, file := range snapshot.Files {
		files[file.Path] = struct{}{}
	}
	directories := make(map[string]struct{}, len(snapshot.Directories))
	for _, directory := range snapshot.Directories {
		directories[directory.Path] = struct{}{}
		if _, collision := files[directory.Path]; collision {
			issues = append(issues, "artifact bundle inventory has file/directory collision: "+directory.Path)
		}
		for parent := path.Dir(directory.Path); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if _, collision := files[parent]; collision {
				issues = append(issues, "artifact bundle inventory has file/directory collision: "+parent)
				break
			}
		}
	}
	for _, file := range snapshot.Files {
		for parent := path.Dir(file.Path); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if _, exists := directories[parent]; !exists {
				issues = append(issues, "artifact bundle inventory is missing required directory: "+parent)
			}
		}
	}
	for _, directory := range snapshot.Directories {
		parent := path.Dir(directory.Path)
		if parent != "." && parent != "/" {
			if _, exists := directories[parent]; !exists {
				issues = append(issues, "artifact bundle inventory is missing required directory: "+parent)
			}
		}
	}
	return uniqueSorted(issues)
}

func validateSnapshotBounds(snapshot Snapshot) ([]string, bool) {
	issues := []string{}
	bounded := true
	if len(snapshot.Files) > MaxFiles {
		issues = append(issues, "artifact bundle inventory file limit exceeded")
		bounded = false
	}
	if len(snapshot.Directories) > MaxDirectories {
		issues = append(issues, "artifact bundle inventory directory limit exceeded")
		bounded = false
	}
	if len(snapshot.Files)+len(snapshot.Directories) > MaxEntries {
		issues = append(issues, "artifact bundle inventory total entry limit exceeded")
		bounded = false
	}
	if !bounded {
		return issues, false
	}
	pathBytes := int64(0)
	totalBytes := int64(0)
	for _, file := range snapshot.Files {
		if !utf8.ValidString(file.Path) || utf8.RuneCountInString(file.Path) > MaxPathLength || int64(len(file.Path)) > MaxPathBytes-pathBytes {
			issues = append(issues, "artifact bundle inventory path limit exceeded")
			bounded = false
			break
		}
		pathBytes += int64(len(file.Path))
		if file.Size < 0 || file.Size > MaxTotalBytes-totalBytes {
			issues = append(issues, "artifact bundle inventory byte limit exceeded")
			bounded = false
			break
		}
		totalBytes += file.Size
	}
	if bounded {
		for _, directory := range snapshot.Directories {
			if !utf8.ValidString(directory.Path) || utf8.RuneCountInString(directory.Path) > MaxPathLength || int64(len(directory.Path)) > MaxPathBytes-pathBytes {
				issues = append(issues, "artifact bundle inventory path limit exceeded")
				bounded = false
				break
			}
			pathBytes += int64(len(directory.Path))
		}
	}
	return issues, bounded
}

func uniqueSorted(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
