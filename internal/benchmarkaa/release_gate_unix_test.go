//go:build darwin || linux

package benchmarkaa

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAABundleRejectsHardlinkAndFIFOClosure(t *testing.T) {
	fixture := produceAAFixture(t)
	archivePath := filepath.Join(t.TempDir(), "aa-calibration.tar.gz")
	bundle, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, archivePath, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name      string
		wantIssue string
		mutate    func(*testing.T, string)
	}{
		{
			name:      "hardlink",
			wantIssue: "hardlinked file",
			mutate: func(t *testing.T, root string) {
				source := filepath.Join(root, "runs", "benchmark-aa", fixture.result.RunID, "summary.md")
				if err := os.Link(source, filepath.Join(root, "unsafe-hardlink")); err != nil {
					t.Skipf("hardlink unavailable: %v", err)
				}
			},
		},
		{
			name:      "fifo",
			wantIssue: "non-regular file",
			mutate: func(t *testing.T, root string) {
				if err := syscall.Mkfifo(filepath.Join(root, "unsafe-pipe"), 0o644); err != nil {
					t.Skipf("FIFO unavailable: %v", err)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			extractRoot := t.TempDir()
			extractAABundle(t, archivePath, extractRoot)
			root := filepath.Join(extractRoot, bundle.RootName)
			test.mutate(t, root)
			runDir := filepath.Join(root, "runs", "benchmark-aa", fixture.result.RunID)
			verification, verifyErr := VerifyBundle(root, runDir)
			if verifyErr != nil {
				t.Fatal(verifyErr)
			}
			if verification.IsValid() || !aaReasonContains(verification.Issues, test.wantIssue) {
				t.Fatalf("%s closure tamper was not rejected with %q: %v", test.name, test.wantIssue, verification.Issues)
			}
			if !aaReasonContains(verification.Issues, "scan A/A bundle closure") {
				t.Fatalf("%s was not rejected by bundle closure verification: %v", test.name, verification.Issues)
			}
		})
	}
}

func TestAABundleRejectsSpecialModeOnExtractedRoot(t *testing.T) {
	fixture := produceAAFixture(t)
	archivePath := filepath.Join(t.TempDir(), "aa-calibration.tar.gz")
	bundle, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, archivePath, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	extractRoot := t.TempDir()
	extractAABundle(t, archivePath, extractRoot)
	root := filepath.Join(extractRoot, bundle.RootName)
	if err := os.Chmod(root, 0o755|os.ModeSticky); err != nil {
		t.Skipf("special directory mode unavailable: %v", err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSticky == 0 {
		t.Skip("filesystem does not preserve sticky directory mode")
	}
	runDir := filepath.Join(root, "runs", "benchmark-aa", fixture.result.RunID)
	verification, err := VerifyBundle(root, runDir)
	if err != nil {
		t.Fatal(err)
	}
	if verification.IsValid() || !aaReasonContains(verification.Issues, "bundle root is not a real 0755 directory") {
		t.Fatalf("special-mode bundle root was not rejected: %v", verification.Issues)
	}
}
