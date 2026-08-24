//go:build darwin || linux

package nativetoolchain

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestVerifySnapshotRejectsExternalHardlinks(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "hardlinks"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		relative string
		want     string
	}{
		{name: "manifest", relative: ManifestName, want: "manifest is missing or unsafe"},
		{name: "binary", relative: filepath.Join("bin", "psql"), want: "binary is missing or unsafe"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "snapshot")
			if err := Snapshot(installation, directory); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(t.TempDir(), "external-hardlink")
			if err := os.Link(filepath.Join(directory, test.relative), alias); err != nil {
				t.Skipf("hardlinks unavailable: %v", err)
			}
			if _, err := VerifySnapshot(directory, installation.Manifest.Digest); err != nil {
				t.Fatalf("legacy A/B snapshot acceptance changed: %v", err)
			}
			if _, err := VerifySnapshotBounded(directory, installation.Manifest.Digest); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("external hardlink passed: got %v, want %q", err, test.want)
			}
		})
	}
}

func TestVerifySnapshotRejectsSpecialExpectedFiles(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "special-files"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		relative string
		want     string
	}{
		{name: "manifest", relative: ManifestName, want: "manifest is missing or unsafe"},
		{name: "binary", relative: filepath.Join("bin", "psql"), want: "binary is missing or unsafe"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "snapshot")
			if err := Snapshot(installation, directory); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(directory, test.relative)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0o644); err != nil {
				t.Skipf("FIFO unavailable: %v", err)
			}
			if _, err := VerifySnapshot(directory, installation.Manifest.Digest); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("special expected file passed: got %v, want %q", err, test.want)
			}
		})
	}
}
