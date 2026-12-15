package benchmarkstudy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

func readJSON(path string, value any) error {
	return strictjson.LoadFileRequired(path, maxStudyJSONBytes, value)
}

func writeJSON(path string, value any) error {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeExclusive(path, append(content, '\n'))
}

func writeExclusive(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o644); err != nil {
		_ = file.Close()
		return err
	}
	_, writeErr := file.Write(content)
	syncErr := file.Sync()
	closeErr := file.Close()
	for _, err := range []error{writeErr, syncErr, closeErr} {
		if err != nil {
			return err
		}
	}
	return nil
}

func fileRef(root, reference string) (FileRef, error) {
	path, err := safeJoin(root, reference)
	if err != nil {
		return FileRef{}, err
	}
	content, err := strictjson.ReadFile(path, maxStudyJSONBytes)
	if err != nil {
		return FileRef{}, err
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0o644 {
		return FileRef{}, fmt.Errorf("study file must be regular 0644")
	}
	return FileRef{Path: filepath.ToSlash(reference), Digest: evidence.DigestBytes(content), Size: int64(len(content))}, nil
}

func checkFileRef(root, reference string, want FileRef) error {
	actual, err := fileRef(root, reference)
	if err != nil {
		return err
	}
	if actual != want {
		return fmt.Errorf("study %s reference mismatch", reference)
	}
	return nil
}
