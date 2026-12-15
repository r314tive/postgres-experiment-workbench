package nativetoolchain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestByteRevalidationAndSnapshotNeverExecuteVersionProbes(t *testing.T) {
	installation, marker := byteOnlyInstallation(t)
	if err := RevalidateBytesBounded(installation); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "snapshot")
	if err := SnapshotBytesBounded(installation, destination); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySnapshotBounded(destination, installation.Manifest.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatalf("byte-only validation ran executable: %v", err)
	}
	if err := SnapshotBytesBounded(installation, destination); err == nil {
		t.Fatal("snapshot overwritten")
	}
}

func TestByteRevalidationRejectsEveryChangedExecutableWithoutRunningIt(t *testing.T) {
	for _, name := range RequiredExecutableNames() {
		t.Run(name, func(t *testing.T) {
			installation, marker := byteOnlyInstallation(t)
			path := filepath.Join(installation.Bindir, name)
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// Same-size replacement proves that bytes, not only stat metadata,
			// are checked before any possible version subprocess.
			content = []byte(strings.Replace(string(content), "echo", "eChO", 1))
			if err := os.WriteFile(path, content, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := RevalidateBytesBounded(installation); err == nil {
				t.Fatal("changed executable accepted")
			}
			if err := SnapshotBytesBounded(installation, filepath.Join(t.TempDir(), "snapshot")); err == nil {
				t.Fatal("changed snapshot accepted")
			}
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Fatalf("rejected executable was invoked: %v", err)
			}
		})
	}
}

func TestByteRevalidationRejectsUnsafeFilesAndUntrustedManifest(t *testing.T) {
	for _, mode := range []string{"missing", "symlink", "hardlink", "directory", "not-executable", "special-mode", "manifest", "size-bound", "aggregate-size-bound"} {
		t.Run(mode, func(t *testing.T) {
			installation, marker := byteOnlyInstallation(t)
			path := filepath.Join(installation.Bindir, "pg_ctl")
			switch mode {
			case "missing", "symlink", "directory":
				if err := os.Rename(path, path+".retained"); err != nil {
					t.Fatal(err)
				}
				if mode == "symlink" {
					if err := os.Symlink(path+".retained", path); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "directory" {
					if err := os.Mkdir(path, 0o755); err != nil {
						t.Fatal(err)
					}
				}
			case "not-executable":
				if err := os.Chmod(path, 0o644); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, path+".alias"); err != nil {
					t.Skipf("hardlink unavailable: %v", err)
				}
			case "special-mode":
				if err := os.Chmod(path, os.ModeSetuid|0o755); err != nil {
					t.Skipf("special mode unavailable: %v", err)
				}
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode()&os.ModeSetuid == 0 {
					t.Skip("filesystem does not retain setuid mode")
				}
			case "manifest":
				installation.Manifest.Binaries[0].Version += " forged"
			case "size-bound":
				installation.Manifest.Binaries[0].Size = maxBinaryBytes + 1
				installation.Manifest.Digest, _ = manifestDigest(installation.Manifest)
			case "aggregate-size-bound":
				for i := range installation.Manifest.Binaries {
					installation.Manifest.Binaries[i].Size = maxBinaryBytes
				}
				installation.Manifest.Digest, _ = manifestDigest(installation.Manifest)
			}
			if err := RevalidateBytesBounded(installation); err == nil {
				t.Fatal("unsafe byte-only input accepted")
			} else if mode == "aggregate-size-bound" && !strings.Contains(err.Error(), "total binary size") {
				t.Fatalf("aggregate bound did not reject before source reads: %v", err)
			}
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Fatalf("unsafe executable was invoked: %v", err)
			}
		})
	}
}

func byteOnlyInstallation(t *testing.T) (Installation, string) {
	t.Helper()
	bindir := fakeBindir(t, "byte-only-test")
	marker := filepath.Join(filepath.Dir(bindir), "unexpected-probe")
	manifest := Manifest{SchemaVersion: SchemaVersion, ArtifactType: ArtifactType, SourceCommit: Unattested, BuildProvenance: Unattested, Binaries: []Binary{}}
	for _, name := range RequiredExecutableNames() {
		path := filepath.Join(bindir, name)
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		content = append(content, []byte("printf invoked > '"+strings.ReplaceAll(marker, "'", "'\\''")+"'\n")...)
		if err := os.WriteFile(path, content, 0o755); err != nil {
			t.Fatal(err)
		}
		manifest.Binaries = append(manifest.Binaries, Binary{Name: name, Path: "bin/" + name, Digest: evidence.DigestBytes(content), Size: int64(len(content)), Version: name + " accepted reference"})
	}
	var err error
	manifest.Digest, err = manifestDigest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return Installation{Bindir: bindir, Manifest: manifest}, marker
}
