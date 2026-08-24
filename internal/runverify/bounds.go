package runverify

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	maxRunVerdictJSONBytes     = int64(64 << 20)
	maxRunBundleInventoryBytes = int64(64 << 20)
	maxRunBundleInventoryFiles = 100_000

	maxRunMetricsBytes       = int64(16 << 30)
	maxBenchmarkMetricsBytes = int64(64 << 20)
	maxRunMetricsRecordBytes = int64(4 << 20)
	maxBenchmarkRecordBytes  = int64((1 << 20) + 1)

	runBundleReadBatchSize = 256
)

type runBundleScanLimits struct {
	maxFiles       int64
	maxDirectories int64
	maxEntries     int64
	maxPathBytes   int64
	maxTotalBytes  int64
}

var defaultRunBundleScanLimits = runBundleScanLimits{
	// The file ceiling includes the inventory itself, which is excluded from
	// the returned content map but still consumes filesystem resources.
	maxFiles:       maxRunBundleInventoryFiles + 1,
	maxDirectories: 100_000,
	maxEntries:     200_001,
	maxPathBytes:   64 << 20,
	maxTotalBytes:  2 << 40,
}

type boundedCSVReader struct {
	source          io.Reader
	maxBytes        int64
	maxRecordBytes  int64
	bytesRead       int64
	recordBytes     int64
	inQuotes        bool
	quotePending    bool
	atFieldStart    bool
	terminalReadErr error
}

func newBoundedCSVReader(source io.Reader, maxBytes, maxRecordBytes int64) *boundedCSVReader {
	return &boundedCSVReader{
		source: source, maxBytes: maxBytes, maxRecordBytes: maxRecordBytes, atFieldStart: true,
	}
}

// Read enforces the file and logical CSV-record budgets before encoding/csv
// can grow its internal record buffer. Newlines inside quoted fields remain
// part of one logical record; doubled quotes retain quoted-field state.
func (reader *boundedCSVReader) Read(buffer []byte) (int, error) {
	if reader.terminalReadErr != nil {
		return 0, reader.terminalReadErr
	}
	read, sourceErr := reader.source.Read(buffer)
	for index, character := range buffer[:read] {
		if reader.bytesRead >= reader.maxBytes {
			reader.terminalReadErr = fmt.Errorf("CSV input exceeds %d bytes", reader.maxBytes)
			return index, reader.terminalReadErr
		}
		reader.bytesRead++
		reader.recordBytes++
		if reader.recordBytes > reader.maxRecordBytes {
			reader.terminalReadErr = fmt.Errorf("CSV record exceeds %d bytes", reader.maxRecordBytes)
			return index, reader.terminalReadErr
		}
		reader.observeCSVByte(character)
	}
	return read, sourceErr
}

func (reader *boundedCSVReader) observeCSVByte(character byte) {
	if reader.inQuotes {
		if !reader.quotePending {
			if character == '"' {
				reader.quotePending = true
			}
			return
		}
		if character == '"' {
			reader.quotePending = false
			return
		}
		reader.inQuotes = false
		reader.quotePending = false
	}

	switch character {
	case '\n':
		reader.recordBytes = 0
		reader.atFieldStart = true
	case ',':
		reader.atFieldStart = true
	case '"':
		if reader.atFieldStart {
			reader.inQuotes = true
		}
		reader.atFieldStart = false
	default:
		reader.atFieldStart = false
	}
}

type pendingRunBundleDirectory struct {
	path     string
	relative string
}

func scanRunBundleClosure(result *Result, root, excluded string, limits runBundleScanLimits) (map[string]os.FileInfo, error) {
	if limits.maxFiles <= 0 || limits.maxDirectories <= 0 || limits.maxEntries <= 0 || limits.maxPathBytes <= 0 || limits.maxTotalBytes <= 0 {
		return nil, fmt.Errorf("run bundle scan limits must be positive")
	}
	actual := make(map[string]os.FileInfo)
	pending := []pendingRunBundleDirectory{{path: root}}
	files, directories, entries := int64(0), int64(1), int64(1)
	pathBytes, totalBytes := int64(0), int64(0)
	if directories > limits.maxDirectories || entries > limits.maxEntries {
		return nil, fmt.Errorf("run bundle directory or entry limit exceeded")
	}

	for len(pending) != 0 {
		last := len(pending) - 1
		directory := pending[last]
		pending = pending[:last]
		err := visitPinnedRunBundleDirectory(directory.path, func(entry os.DirEntry) error {
			relative := entry.Name()
			if directory.relative != "" {
				relative = filepath.ToSlash(filepath.Join(directory.relative, entry.Name()))
			}
			if int64(len(relative)) > limits.maxPathBytes-pathBytes {
				return fmt.Errorf("run bundle path-byte limit exceeded")
			}
			pathBytes += int64(len(relative))
			info, err := entry.Info()
			if err != nil {
				return err
			}
			entries++
			if entries > limits.maxEntries {
				return fmt.Errorf("run bundle entry limit exceeded")
			}
			path := filepath.Join(directory.path, entry.Name())
			if info.IsDir() {
				directories++
				if directories > limits.maxDirectories {
					return fmt.Errorf("run bundle directory limit exceeded")
				}
				pending = append(pending, pendingRunBundleDirectory{path: path, relative: relative})
				return nil
			}

			files++
			if files > limits.maxFiles {
				return fmt.Errorf("run bundle file limit exceeded")
			}
			if info.Size() < 0 || info.Size() > limits.maxTotalBytes-totalBytes {
				return fmt.Errorf("run bundle byte limit exceeded")
			}
			totalBytes += info.Size()
			if !info.Mode().IsRegular() {
				addIssue(result, "%s contains unsupported non-regular path: %s", excluded, relative)
				return nil
			}
			if relative != excluded {
				actual[relative] = info
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return actual, nil
}

// visitPinnedRunBundleDirectory batches directory reads and confirms that the
// opened handle is the same non-symlink directory selected by Lstat. The
// callback applies the global closure budgets before another batch is read.
func visitPinnedRunBundleDirectory(path string, visit func(os.DirEntry) error) error {
	pathInfo, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.IsDir() {
		return fmt.Errorf("run bundle path is not a non-symlink directory: %s", path)
	}
	handle, err := openRunVerifyNoFollow(path)
	if err != nil {
		return err
	}
	defer handle.Close()
	openedInfo, err := handle.Stat()
	if err != nil {
		return err
	}
	if !openedInfo.IsDir() || !os.SameFile(pathInfo, openedInfo) {
		return fmt.Errorf("run bundle directory changed while it was being opened: %s", path)
	}

	for {
		batch, readErr := handle.ReadDir(runBundleReadBatchSize)
		for _, entry := range batch {
			if err := visit(entry); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			terminal, statErr := handle.Stat()
			after, pathErr := os.Lstat(path)
			if statErr != nil || pathErr != nil || !terminal.IsDir() || terminal.Mode() != openedInfo.Mode() ||
				after.Mode()&os.ModeSymlink != 0 || !after.IsDir() || after.Mode() != terminal.Mode() ||
				!os.SameFile(openedInfo, terminal) || !os.SameFile(terminal, after) {
				return fmt.Errorf("run bundle directory changed while it was being read: %s", path)
			}
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
