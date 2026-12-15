//go:build darwin || linux

package benchmarkaa

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestVerifierRejectsHardlinksAndSpecialModeBits(t *testing.T) {
	t.Run("hardlink", func(t *testing.T) {
		directory := t.TempDir()
		if err := os.Chmod(directory, aaArtifactDirectoryMode); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(directory, "result.json")
		if err := os.WriteFile(path, []byte("{}\n"), aaArtifactFileMode); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(path, filepath.Join(filepath.Dir(path), "result-link.json")); err != nil {
			t.Skipf("hardlink unavailable: %v", err)
		}
		verification := VerifyResult{Issues: []string{}}
		checkArtifactFilesystem(&verification, directory)
		if !aaIssueContains(verification.Issues, "non-hardlinked") {
			t.Fatalf("hardlinked artifact was accepted: %v", verification.Issues)
		}
	})

	t.Run("special bits", func(t *testing.T) {
		directory := t.TempDir()
		if err := os.Chmod(directory, aaArtifactDirectoryMode); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(directory, "result.json")
		if err := os.WriteFile(path, []byte("{}\n"), aaArtifactFileMode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, aaArtifactFileMode|os.ModeSetuid); err != nil {
			t.Skipf("special mode unavailable: %v", err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSetuid == 0 {
			t.Skip("filesystem does not preserve setuid mode")
		}
		verification := VerifyResult{Issues: []string{}}
		checkArtifactFilesystem(&verification, directory)
		if !aaIssueContains(verification.Issues, "0644 file") {
			t.Fatalf("special mode bits were accepted: %v", verification.Issues)
		}
	})
}

func TestInitializeArtifactDirNormalizesModesUnderRestrictiveUmask(t *testing.T) {
	previous := syscall.Umask(0o077)
	defer syscall.Umask(previous)

	destination := filepath.Join(t.TempDir(), "aa-canonical-modes")
	if err := initializeArtifactDir(destination, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{
		destination,
		filepath.Join(destination, "qualification"),
		filepath.Join(destination, "blocks"),
	} {
		info, err := os.Lstat(directory)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != os.ModeDir|aaArtifactDirectoryMode {
			t.Fatalf("%s mode = %v, want drwxr-xr-x", directory, info.Mode())
		}
	}
}
