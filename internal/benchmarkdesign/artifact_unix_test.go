//go:build darwin || linux

package benchmarkdesign

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestVerifierAndBundleRejectSymlinkHardlinkFIFOAndSpecialBits(t *testing.T) {
	fixture := produceDesignAAFixture(t, "unsafe-entry-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptions("unsafe-entry-study"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "bundle.tar.gz"), time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		mutate func(*testing.T, string, string)
		want   string
	}{
		{
			name: "symlink",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Symlink(BundleInventoryName, filepath.Join(root, "unsafe-symlink")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
			want: "contains symlink",
		},
		{
			name: "hardlink",
			mutate: func(t *testing.T, root, designDir string) {
				if err := os.Link(filepath.Join(designDir, "summary.md"), filepath.Join(root, "unsafe-hardlink")); err != nil {
					t.Skipf("hardlink unavailable: %v", err)
				}
			},
			want: "hardlinked file",
		},
		{
			name: "fifo",
			mutate: func(t *testing.T, root, _ string) {
				if err := syscall.Mkfifo(filepath.Join(root, "unsafe-fifo"), 0o644); err != nil {
					t.Skipf("FIFO unavailable: %v", err)
				}
			},
			want: "non-regular file",
		},
		{
			name: "special mode bits",
			mutate: func(t *testing.T, _, designDir string) {
				path := filepath.Join(designDir, "summary.md")
				if err := os.Chmod(path, 0o644|os.ModeSetuid); err != nil {
					t.Skipf("special mode unavailable: %v", err)
				}
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode()&os.ModeSetuid == 0 {
					t.Skip("filesystem did not retain the special mode bit")
				}
			},
			want: "special mode bits",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := extractDesignBundle(t, bundle.Output, t.TempDir())
			designDir := filepath.Join(root, "runs", "benchmark-design", created.Design.DesignID)
			test.mutate(t, root, designDir)
			verification, err := VerifyBundle(root, designDir)
			if err != nil {
				t.Fatal(err)
			}
			if verification.IsValid() || !designIssuesContain(verification.Issues, test.want) {
				t.Fatalf("unsafe %s passed or omitted %q: %v", test.name, test.want, verification.Issues)
			}
		})
	}

	if err := os.Symlink("summary.md", filepath.Join(created.Dir, "unsafe-source-link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	output := filepath.Join(t.TempDir(), "must-not-exist.tar.gz")
	if _, err := CreateBundle(fixture.root, created.Dir, output, time.Unix(1_700_000_000, 0).UTC()); err == nil || !strings.Contains(err.Error(), "benchmark design is invalid") {
		t.Fatalf("unsafe live design entered bundle creation: %v", err)
	}
	if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
		t.Fatalf("bundle exists after unsafe source rejection: %v", statErr)
	}
}
