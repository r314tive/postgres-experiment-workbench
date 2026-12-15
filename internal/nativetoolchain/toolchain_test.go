package nativetoolchain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestInspectSnapshotVerifyRelocateAndTamper(t *testing.T) {
	bindir := fakeBindir(t, "baseline")
	installation, err := Inspect(bindir)
	if err != nil {
		t.Fatal(err)
	}
	if installation.Manifest.SourceCommit != Unattested || installation.Manifest.BuildProvenance != Unattested {
		t.Fatalf("fake provenance was invented: %#v", installation.Manifest)
	}
	snapshot := filepath.Join(t.TempDir(), "toolchain")
	if err := Snapshot(installation, snapshot); err != nil {
		t.Fatal(err)
	}
	relocated := filepath.Join(t.TempDir(), "relocated")
	if err := os.Rename(snapshot, relocated); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySnapshot(relocated, installation.Manifest.Digest); err != nil {
		t.Fatalf("relocated snapshot did not verify: %v", err)
	}
	if _, err := VerifySnapshotBounded(relocated, installation.Manifest.Digest); err != nil {
		t.Fatalf("relocated snapshot did not pass bounded verification: %v", err)
	}
	for _, binary := range installation.Manifest.Binaries {
		info, err := os.Lstat(filepath.Join(relocated, filepath.FromSlash(binary.Path)))
		if err != nil || info.Mode().Perm()&0o111 != 0 {
			t.Fatalf("identity-only snapshot unexpectedly executable: %s (%v)", binary.Path, err)
		}
	}
	if err := os.WriteFile(filepath.Join(relocated, "bin", "postgres"), []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySnapshot(relocated, installation.Manifest.Digest); err == nil || !(strings.Contains(err.Error(), "digest mismatch") || strings.Contains(err.Error(), "missing or unsafe")) {
		t.Fatalf("tampered snapshot passed: %v", err)
	}
}

func TestInspectRejectsSymlinkSameDigestAndMutation(t *testing.T) {
	baseline := fakeBindir(t, "same")
	candidate := fakeBindir(t, "same")
	left, err := Inspect(baseline)
	if err != nil {
		t.Fatal(err)
	}
	right, err := Inspect(candidate)
	if err != nil {
		t.Fatal(err)
	}
	if left.Manifest.Digest != right.Manifest.Digest {
		t.Fatalf("byte-identical toolchains have different digests")
	}
	if err := os.WriteFile(filepath.Join(candidate, "pgbench"), []byte("#!/bin/sh\necho pgbench-mutated --version\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Revalidate(right); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("mutated installation passed revalidation: %v", err)
	}

	symlinkDir := fakeBindir(t, "symlink")
	if err := os.Remove(filepath.Join(symlinkDir, "psql")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(symlinkDir, "postgres"), filepath.Join(symlinkDir, "psql")); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(symlinkDir); err == nil || !strings.Contains(err.Error(), "non-symlink") {
		t.Fatalf("symlinked executable passed: %v", err)
	}
	nonExecutable := fakeBindir(t, "mode")
	if err := os.Chmod(filepath.Join(nonExecutable, "pgbench"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(nonExecutable); err == nil || !strings.Contains(err.Error(), "executable regular") {
		t.Fatalf("non-executable binary passed: %v", err)
	}
}

func TestRequireComparableVersionsChecksEverySelectedTool(t *testing.T) {
	left, err := Inspect(fakeBindir(t, "left"))
	if err != nil {
		t.Fatal(err)
	}
	right, err := Inspect(fakeBindir(t, "right"))
	if err != nil {
		t.Fatal(err)
	}
	for index := range right.Manifest.Binaries {
		if right.Manifest.Binaries[index].Name == "createdb" {
			right.Manifest.Binaries[index].Version += "-different"
			break
		}
	}
	if err := RequireComparableVersions(left.Manifest, right.Manifest); err == nil || !strings.Contains(err.Error(), "createdb version identity differs") {
		t.Fatalf("non-core tool version mismatch passed: %v", err)
	}
}

func TestVerifySnapshotRejectsStrictJSONAndUnexpectedEntries(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, directory string, installation Installation)
		want   string
	}{
		{"unknown JSON field", func(t *testing.T, directory string, _ Installation) {
			path := filepath.Join(directory, ManifestName)
			content, _ := os.ReadFile(path)
			content = []byte(strings.Replace(string(content), `"artifact_type":`, `"unknown": true, "artifact_type":`, 1))
			if err := os.WriteFile(path, content, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "unknown field"},
		{"duplicate JSON field", func(t *testing.T, directory string, _ Installation) {
			path := filepath.Join(directory, ManifestName)
			content, _ := os.ReadFile(path)
			content = []byte(strings.Replace(string(content), `"artifact_type":`, `"artifact_type": "pgworkbench.native-toolchain", "artifact_type":`, 1))
			if err := os.WriteFile(path, content, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "duplicate JSON object key"},
		{"trailing JSON", func(t *testing.T, directory string, _ Installation) {
			path := filepath.Join(directory, ManifestName)
			content, _ := os.ReadFile(path)
			if err := os.WriteFile(path, append(content, []byte("{}\n")...), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "trailing"},
		{"extra file", func(t *testing.T, directory string, _ Installation) {
			if err := os.WriteFile(filepath.Join(directory, "extra"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "unexpected file"},
		{"extra directory", func(t *testing.T, directory string, _ Installation) {
			if err := os.Mkdir(filepath.Join(directory, "extra"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "unexpected directory"},
		{"symlink binary", func(t *testing.T, directory string, _ Installation) {
			path := filepath.Join(directory, "bin", "psql")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("postgres", path); err != nil {
				t.Fatal(err)
			}
		}, "missing or unsafe"},
		{"executable snapshot mode", func(t *testing.T, directory string, _ Installation) {
			if err := os.Chmod(filepath.Join(directory, "bin", "pgbench"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "missing or unsafe"},
		{"manifest mode", func(t *testing.T, directory string, _ Installation) {
			if err := os.Chmod(filepath.Join(directory, ManifestName), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "manifest is missing or unsafe"},
		{"root directory mode", func(t *testing.T, directory string, _ Installation) {
			if err := os.Chmod(directory, 0o700); err != nil {
				t.Fatal(err)
			}
		}, "snapshot is missing or unsafe"},
		{"bin directory mode", func(t *testing.T, directory string, _ Installation) {
			if err := os.Chmod(filepath.Join(directory, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "unexpected directory"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			installation, err := Inspect(fakeBindir(t, test.name))
			if err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(t.TempDir(), "snapshot")
			if err := Snapshot(installation, directory); err != nil {
				t.Fatal(err)
			}
			test.mutate(t, directory, installation)
			if _, err := VerifySnapshot(directory, installation.Manifest.Digest); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("mutation passed: got %v, want %q", err, test.want)
			}
		})
	}
}

func TestVerifySnapshotBoundsManifestRead(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "bounded-manifest"))
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "snapshot")
	if err := Snapshot(installation, directory); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(directory, ManifestName)
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	padding := int(maxManifestBytes) - len(content)
	if padding < 0 {
		t.Fatalf("ordinary manifest is already larger than the verifier limit: %d", len(content))
	}
	content = append(content, bytes.Repeat([]byte{' '}, padding)...)
	if err := os.WriteFile(manifestPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySnapshot(directory, installation.Manifest.Digest); err != nil {
		t.Fatalf("manifest at the inclusive byte limit was rejected: %v", err)
	}
	if err := os.WriteFile(manifestPath, append(content, ' '), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySnapshot(directory, installation.Manifest.Digest); err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("oversized manifest passed: %v", err)
	}
}

func TestBoundedBinarySizeContractPreservesLegacyManifestAcceptance(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "bounded-binaries"))
	if err != nil {
		t.Fatal(err)
	}
	bounded := installation.Manifest
	bounded.Binaries = append([]Binary(nil), installation.Manifest.Binaries...)
	for index := range bounded.Binaries {
		bounded.Binaries[index].Size = 1
	}
	bounded.Binaries[0].Size = maxBinaryBytes
	bounded.Binaries[1].Size = maxBinaryBytes
	bounded.Binaries[2].Size = maxBinaryBytes
	bounded.Binaries[3].Size = maxBinaryBytes - 3
	if err := validateBoundedBinarySizes(bounded.Binaries); err != nil {
		t.Fatalf("manifest at the exact aggregate byte limit was rejected by the bounded scanner: %v", err)
	}

	perBinary := bounded
	perBinary.Binaries = append([]Binary(nil), bounded.Binaries...)
	perBinary.Binaries[0].Size = maxBinaryBytes + 1
	perBinary.Digest, err = manifestDigest(perBinary)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyManifest(perBinary); err != nil {
		t.Fatalf("legacy v1 manifest size acceptance changed: %v", err)
	}
	if err := validateBoundedBinarySizes(perBinary.Binaries); err == nil || !strings.Contains(err.Error(), "binary size") {
		t.Fatalf("oversized binary identity passed bounded scanning: %v", err)
	}

	aggregate := bounded
	aggregate.Binaries = append([]Binary(nil), bounded.Binaries...)
	for index := range aggregate.Binaries {
		aggregate.Binaries[index].Size = 1
	}
	for index := 0; index < 4; index++ {
		aggregate.Binaries[index].Size = maxBinaryBytes
	}
	if err := validateBoundedBinarySizes(aggregate.Binaries); err == nil || !strings.Contains(err.Error(), "total binary size") {
		t.Fatalf("oversized aggregate identity passed bounded scanning: %v", err)
	}
}

func TestVerifySnapshotRejectsConsistentOversizedSparseBinaryBeforeDigest(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "oversized-sparse-binary"))
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "snapshot")
	if err := Snapshot(installation, directory); err != nil {
		t.Fatal(err)
	}
	manifest := installation.Manifest
	manifest.Binaries = append([]Binary(nil), installation.Manifest.Binaries...)
	manifest.Binaries[0].Size = maxBinaryBytes + 1
	manifest.Digest, err = manifestDigest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ManifestName), append(content, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	oversizedPath := filepath.Join(directory, filepath.FromSlash(manifest.Binaries[0].Path))
	if err := os.Truncate(oversizedPath, maxBinaryBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySnapshotBounded(directory, manifest.Digest); err == nil || !strings.Contains(err.Error(), "binary size") {
		t.Fatalf("consistent oversized sparse binary reached digest verification: %v", err)
	}
}

func TestInspectBoundedRejectsOversizedSparseBinaryBeforeDigest(t *testing.T) {
	bindir := fakeBindir(t, "inspect-oversized-sparse-binary")
	path := filepath.Join(bindir, "postgres")
	if err := os.Truncate(path, maxBinaryBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectBounded(bindir); err == nil || !strings.Contains(err.Error(), "bounded toolchain contract") {
		t.Fatalf("bounded inspection accepted an oversized sparse binary: %v", err)
	}
}

func TestVersionLengthProducerVerifierParity(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "version-length"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		version string
		valid   bool
	}{
		{name: "codepoint boundary", version: strings.Repeat("界", maxVersionCodePoints), valid: true},
		{name: "codepoint overflow", version: strings.Repeat("界", maxVersionCodePoints+1), valid: false},
		{name: "probe byte flood", version: strings.Repeat("x", maxVersionProbeBytes+1), valid: false},
		{name: "invalid UTF-8", version: string([]byte{0xff}), valid: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := installation.Manifest
			manifest.Binaries = append([]Binary(nil), installation.Manifest.Binaries...)
			manifest.Binaries[0].Version = test.version
			manifest.Digest, err = manifestDigest(manifest)
			if err != nil {
				t.Fatal(err)
			}
			verifyErr := VerifyManifest(manifest)
			if (verifyErr == nil) != test.valid {
				t.Fatalf("verifier validity = %t (%v), want %t", verifyErr == nil, verifyErr, test.valid)
			}
			if !utf8.ValidString(test.version) {
				return
			}
			executable := filepath.Join(t.TempDir(), "version-probe")
			script := "#!/bin/sh\nprintf '%s\\n' '" + test.version + "'\n"
			if err := os.WriteFile(executable, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			_, producerErr := observeVersion(executable)
			if (producerErr == nil) != test.valid {
				t.Fatalf("producer validity = %t (%v), want %t", producerErr == nil, producerErr, test.valid)
			}
			_, boundedProducerErr := observeVersionBounded(executable)
			if (boundedProducerErr == nil) != test.valid {
				t.Fatalf("bounded producer validity = %t (%v), want %t", boundedProducerErr == nil, boundedProducerErr, test.valid)
			}
		})
	}
}

func TestVerifySnapshotBoundsDirectoryFloods(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "bounded-directories"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		relative string
	}{
		{name: "root", relative: ""},
		{name: "bin", relative: "bin"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "snapshot")
			if err := Snapshot(installation, directory); err != nil {
				t.Fatal(err)
			}
			floodDirectory := filepath.Join(directory, test.relative)
			for index := 0; index < 256; index++ {
				path := filepath.Join(floodDirectory, fmt.Sprintf("extra-%03d", index))
				if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := VerifySnapshot(directory, installation.Manifest.Digest); err == nil || !strings.Contains(err.Error(), "unexpected file") {
				t.Fatalf("%s directory flood passed: %v", test.name, err)
			}
		})
	}
}

func TestManifestJSONRoundTripHasNoLocalBindir(t *testing.T) {
	installation, err := Inspect(fakeBindir(t, "portable"))
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(installation.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), installation.Bindir) || strings.Contains(string(content), t.TempDir()) {
		t.Fatalf("portable manifest contains a local absolute path: %s", content)
	}
}

func fakeBindir(t *testing.T, identity string) string {
	t.Helper()
	bindir := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bindir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range RequiredExecutableNames() {
		content := "#!/bin/sh\necho '" + name + " (PostgreSQL) " + identity + "'\n"
		if err := os.WriteFile(filepath.Join(bindir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bindir
}
