//go:build darwin || linux

package artifactbundle

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCopyTreeRejectsHardlinksAndSpecialFiles(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*testing.T, string)
		wantIssue string
	}{
		{
			name: "hardlink",
			mutate: func(t *testing.T, root string) {
				writeArtifactFile(t, filepath.Join(root, "file.txt"), "file\n", 0o644)
				if err := os.Link(filepath.Join(root, "file.txt"), filepath.Join(root, "link.txt")); err != nil {
					t.Skipf("hardlink unavailable: %v", err)
				}
			},
			wantIssue: "hardlinked file",
		},
		{
			name: "fifo",
			mutate: func(t *testing.T, root string) {
				if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
					t.Skipf("FIFO unavailable: %v", err)
				}
			},
			wantIssue: "non-regular file",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := t.TempDir()
			test.mutate(t, source)
			destination := filepath.Join(t.TempDir(), "bundle")
			if err := CopyTree(source, destination); err == nil || !strings.Contains(err.Error(), test.wantIssue) {
				t.Fatalf("CopyTree() error = %v, want issue containing %q", err, test.wantIssue)
			}
			if _, err := os.Lstat(destination); !os.IsNotExist(err) {
				t.Fatalf("failed copy left destination behind: %v", err)
			}
		})
	}
}

func TestStageBenchmarkTreeKeepsLegacyInputsAndNormalizesCopies(t *testing.T) {
	root, dst := t.TempDir(), filepath.Join(t.TempDir(), "series")
	file := filepath.Join(root, "first")
	writeArtifactFile(t, file, "data", 0o755)
	if err := os.Link(file, filepath.Join(root, "second")); err != nil {
		t.Skipf("hardlinks unavailable: %v", err)
	}
	if err := os.Chmod(root, os.ModeSetgid|0o755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := StageBenchmarkTree(root, dst); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(root)
	if err != nil || after.Mode() != before.Mode() {
		t.Fatal("source mode changed")
	}
	info, err := os.Stat(dst)
	if err != nil || info.Mode() != os.ModeDir|DirectoryMode {
		t.Fatal("destination inherited special bits or umask")
	}
	// Scan also rejects hard links and executable files.
	got, err := Scan(dst, "")
	if err != nil || len(got.Files) != 2 || got.Files[0].Digest != got.Files[1].Digest {
		t.Fatalf("want two independent normalized copies: %v %v", got, err)
	}
}

func TestScanRejectsHardlinksAndSpecialFiles(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*testing.T, string)
		wantIssue string
	}{
		{
			name: "hardlink",
			mutate: func(t *testing.T, root string) {
				if err := os.Link(filepath.Join(root, "artifact.txt"), filepath.Join(root, "artifact-link.txt")); err != nil {
					t.Skipf("hardlink unavailable: %v", err)
				}
			},
			wantIssue: "hardlinked file",
		},
		{
			name: "fifo",
			mutate: func(t *testing.T, root string) {
				if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
					t.Skipf("FIFO unavailable: %v", err)
				}
			},
			wantIssue: "non-regular file",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := normalizedTree(t)
			test.mutate(t, root)
			if _, err := Scan(root, "inventory.json"); err == nil || !strings.Contains(err.Error(), test.wantIssue) {
				t.Fatalf("Scan() error = %v, want issue containing %q", err, test.wantIssue)
			}
		})
	}
}
