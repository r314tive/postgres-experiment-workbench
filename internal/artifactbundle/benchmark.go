package artifactbundle

import (
	"fmt"
	"os"
	"path/filepath"
)

// StageBenchmarkTree copies an already verified series or linked run into
// a private staging tree. These formats predate CopyTree's input limits:
// they accept inherited directory bits and multiple names for regular files.
// Store independent, non-executable copies. Never change the source modes.
func StageBenchmarkTree(source, destination string) error {
	root, err := canonicalSourceDirectory(source)
	if err != nil {
		return err
	}
	target, _, err := prepareDestinationRoot(root, destination)
	if err != nil {
		return err
	}
	// The caller discards the entire private stage on error.
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(target, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("bundle source contains symlink: %s", path)
		case info.IsDir():
			if rel == "." {
				return nil
			}
			if err := os.Mkdir(dst, DirectoryMode); err != nil {
				return err
			}
			return os.Chmod(dst, DirectoryMode)
		case info.Mode().IsRegular():
			return copyRegularFile(path, dst, info, benchmarkSource)
		default:
			return fmt.Errorf("bundle source contains non-regular file: %s", path)
		}
	})
}
