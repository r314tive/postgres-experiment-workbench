//go:build darwin || linux

package benchmarkartifact

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestBenchmarkBundleStageModesUnderRestrictiveUmask(t *testing.T) {
	root, series, _, _, run := writeArtifactFixture(t)
	output := filepath.Join(t.TempDir(), "series.tar.gz")
	// The native toolchain verifier checks modes before tar normalizes them.
	// Keep the process-wide umask change inside this non-parallel test.
	previous := syscall.Umask(0o077)
	defer syscall.Umask(previous)
	_, err := createBundle(root, series, output, time.Unix(0, 0), func(stage string) error {
		for _, path := range []string{series, filepath.Join(series, "result.json"), run, filepath.Join(run, "manifest.env")} {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			info, err := os.Lstat(filepath.Join(stage, rel))
			if err != nil {
				return err
			}
			want := os.FileMode(0o644)
			if info.IsDir() {
				want = os.ModeDir | 0o755
			}
			if info.Mode() != want {
				t.Errorf("staged %s: got %v, want %v", rel, info.Mode(), want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
