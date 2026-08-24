//go:build darwin || linux

package benchmarkaa

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestAASourceClosureRejectsFIFOAndSpecialModeBits(t *testing.T) {
	t.Run("fifo", func(t *testing.T) {
		root := t.TempDir()
		source := filepath.Join(root, "runs", "source")
		if err := os.MkdirAll(source, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(source, "pipe"), 0o600); err != nil {
			t.Skipf("FIFO unavailable: %v", err)
		}
		if _, err := scanSourceClosure(root, aaSourceClosureTestRoots(t, root)); err == nil || !strings.Contains(err.Error(), "unsafe source file") {
			t.Fatalf("source closure accepted a FIFO: %v", err)
		}
	})

	t.Run("special mode", func(t *testing.T) {
		root := t.TempDir()
		source := filepath.Join(root, "runs", "source")
		if err := os.MkdirAll(source, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(source, "special")
		if err := os.WriteFile(file, []byte("special\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, 0o644|os.ModeSetuid); err != nil {
			t.Skipf("setuid mode unavailable: %v", err)
		}
		info, err := os.Lstat(file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSetuid == 0 {
			t.Skip("filesystem did not retain the setuid bit")
		}
		if _, err := scanSourceClosure(root, aaSourceClosureTestRoots(t, root)); err == nil || !strings.Contains(err.Error(), "unsafe source file") {
			t.Fatalf("source closure accepted special mode bits: %v", err)
		}
	})
}
