//go:build darwin || linux

package benchmarkstudy

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
)

func TestStudyStageModes(t *testing.T) {
	stage := t.TempDir()
	if err := os.Chmod(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	previous := syscall.Umask(0o077)
	defer syscall.Umask(previous)
	for _, path := range []string{"inputs/experiments/ab", "inputs/experiments/cd", "qualification"} {
		dir, err := stageDirectory(stage, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeExclusive(filepath.Join(dir, "spec"), []byte("fixture")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := artifactbundle.Scan(stage, ""); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(stage); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("private stage mode changed: %v, %v", info, err)
	}
}
