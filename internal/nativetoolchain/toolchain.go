// Package nativetoolchain records the exact executable bytes used by a native
// PostgreSQL benchmark arm. The manifest is byte identity evidence only: it
// deliberately does not infer a source commit or build provenance from a
// version string.
package nativetoolchain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

const (
	SchemaVersion = "pgworkbench.native-toolchain/v1"
	ArtifactType  = "pgworkbench.native-toolchain"
	Unattested    = "unattested"
	ManifestName  = "manifest.json"
	// A valid v1 manifest has exactly seven binary records and bounds every
	// version string. One MiB leaves ample encoding headroom while preventing
	// an untrusted snapshot from forcing an unbounded manifest allocation.
	maxManifestBytes int64 = 1 << 20
	// Native PostgreSQL executables are far smaller than these ceilings even in
	// ordinary instrumented builds. Bound both a single sparse-file digest and
	// the aggregate work across the fixed seven-file snapshot.
	maxBinaryBytes       int64 = 256 << 20
	maxTotalBinaryBytes  int64 = 1 << 30
	maxVersionCodePoints       = 1024
	maxVersionProbeBytes       = maxVersionCodePoints*utf8.UTFMax + 2
	// Version probes run trusted local PostgreSQL files before reservation.
	// Keep them bounded while allowing scheduler headroom in concurrent CI.
	versionTimeout = 30 * time.Second
)

var requiredExecutables = []string{"createdb", "initdb", "pg_ctl", "pg_isready", "pgbench", "postgres", "psql"}

func RequiredExecutableNames() []string { return append([]string(nil), requiredExecutables...) }

func Version(manifest Manifest, name string) string {
	for _, binary := range manifest.Binaries {
		if binary.Name == name {
			return binary.Version
		}
	}
	return ""
}

// RequireComparableVersions prevents this byte-set subject from silently
// becoming a cross-major/version benchmark. It still does not prove that
// sibling share/lib files, dynamic libraries, build flags, or source commits
// are identical; those remain outside this bounded manifest.
func RequireComparableVersions(left, right Manifest) error {
	for _, name := range requiredExecutables {
		leftVersion, rightVersion := Version(left, name), Version(right, name)
		if leftVersion == "" || rightVersion == "" || leftVersion != rightVersion {
			return fmt.Errorf("%s version identity differs: %q != %q", name, leftVersion, rightVersion)
		}
	}
	return nil
}

type Binary struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Digest  string `json:"digest"`
	Size    int64  `json:"size"`
	Version string `json:"version"`
}

type Manifest struct {
	SchemaVersion   string   `json:"schema_version"`
	ArtifactType    string   `json:"artifact_type"`
	SourceCommit    string   `json:"source_commit"`
	BuildProvenance string   `json:"build_provenance"`
	Binaries        []Binary `json:"binaries"`
	Digest          string   `json:"digest"`
}

// Installation retains the local execution path outside the serialized
// contract. Only Manifest is portable and may enter evidence artifacts.
type Installation struct {
	Bindir   string   `json:"-"`
	Manifest Manifest `json:"manifest"`
}

func Inspect(bindir string) (Installation, error) {
	return inspect(bindir, false)
}

// InspectBounded applies the resource ceilings required by the A/A evidence
// path without narrowing the legacy native-toolchain/v1 A/B API.
func InspectBounded(bindir string) (Installation, error) {
	return inspect(bindir, true)
}

func inspect(bindir string, bounded bool) (Installation, error) {
	if bindir == "" || !filepath.IsAbs(bindir) || filepath.Clean(bindir) != bindir {
		return Installation{}, fmt.Errorf("native PostgreSQL bindir must be a clean absolute path")
	}
	info, err := os.Lstat(bindir)
	if err != nil {
		return Installation{}, fmt.Errorf("inspect native PostgreSQL bindir: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Installation{}, fmt.Errorf("native PostgreSQL bindir must be a real directory: %s", bindir)
	}
	manifest := Manifest{
		SchemaVersion:   SchemaVersion,
		ArtifactType:    ArtifactType,
		SourceCommit:    Unattested,
		BuildProvenance: Unattested,
		Binaries:        make([]Binary, 0, len(requiredExecutables)),
	}
	var totalBinaryBytes int64
	for _, name := range requiredExecutables {
		path := filepath.Join(bindir, name)
		binaryInfo, err := os.Lstat(path)
		if err != nil {
			return Installation{}, fmt.Errorf("inspect required native PostgreSQL executable %s: %w", name, err)
		}
		if !binaryInfo.Mode().IsRegular() || binaryInfo.Mode()&os.ModeSymlink != 0 || binaryInfo.Mode().Perm()&0o111 == 0 {
			return Installation{}, fmt.Errorf("required native PostgreSQL executable must be an executable regular non-symlink file: %s", path)
		}
		if binaryInfo.Size() <= 0 {
			return Installation{}, fmt.Errorf("required native PostgreSQL executable must be non-empty: %s", path)
		}
		if bounded && (binaryInfo.Size() > maxBinaryBytes || binaryInfo.Size() > maxTotalBinaryBytes-totalBinaryBytes) {
			return Installation{}, fmt.Errorf("required native PostgreSQL executable size exceeds the bounded toolchain contract: %s", path)
		}
		if bounded {
			totalBinaryBytes += binaryInfo.Size()
		}
		var digest string
		if bounded {
			digest, err = digestExecutablePinned(path, binaryInfo)
		} else {
			digest, err = evidence.DigestFile(path)
		}
		if err != nil {
			return Installation{}, fmt.Errorf("digest native PostgreSQL executable %s: %w", name, err)
		}
		var version string
		if bounded {
			version, err = observeVersionBounded(path)
		} else {
			version, err = observeVersion(path)
		}
		if err != nil {
			return Installation{}, fmt.Errorf("observe native PostgreSQL executable %s version: %w", name, err)
		}
		postVersionInfo, err := os.Lstat(path)
		if err != nil || !postVersionInfo.Mode().IsRegular() || postVersionInfo.Mode()&os.ModeSymlink != 0 || postVersionInfo.Mode().Perm()&0o111 == 0 || postVersionInfo.Size() != binaryInfo.Size() {
			return Installation{}, fmt.Errorf("native PostgreSQL executable %s changed while observing its version", name)
		}
		var postVersionDigest string
		if bounded {
			postVersionDigest, err = digestExecutablePinned(path, postVersionInfo)
		} else {
			postVersionDigest, err = evidence.DigestFile(path)
		}
		if err != nil || postVersionDigest != digest {
			return Installation{}, fmt.Errorf("native PostgreSQL executable %s changed while observing its version", name)
		}
		manifest.Binaries = append(manifest.Binaries, Binary{
			Name: name, Path: filepath.ToSlash(filepath.Join("bin", name)),
			Digest: digest, Size: binaryInfo.Size(), Version: version,
		})
	}
	manifest.Digest, err = manifestDigest(manifest)
	if err != nil {
		return Installation{}, err
	}
	if err := VerifyManifest(manifest); err != nil {
		return Installation{}, err
	}
	return Installation{Bindir: bindir, Manifest: manifest}, nil
}

// Revalidate proves that the local installation still has the exact byte and
// observed-version identity captured before reservation.
func Revalidate(installation Installation) error {
	return revalidate(installation, false)
}

// RevalidateBounded keeps A/A revalidation inside the same byte ceilings used
// during protocol construction.
func RevalidateBounded(installation Installation) error {
	return revalidate(installation, true)
}

func revalidate(installation Installation, bounded bool) error {
	var (
		current Installation
		err     error
	)
	if bounded {
		current, err = InspectBounded(installation.Bindir)
	} else {
		current, err = Inspect(installation.Bindir)
	}
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current.Manifest, installation.Manifest) {
		return fmt.Errorf("native PostgreSQL toolchain changed after protocol construction")
	}
	return nil
}

// Snapshot copies only the seven identity-bearing executable bytes. It is a
// portable verification closure, not a relocatable PostgreSQL installation.
func Snapshot(installation Installation, destination string) error {
	return snapshot(installation, destination, false)
}

// SnapshotBounded creates and verifies the stricter A/A closure while leaving
// legacy A/B snapshot acceptance unchanged.
func SnapshotBounded(installation Installation, destination string) error {
	return snapshot(installation, destination, true)
}

func snapshot(installation Installation, destination string, bounded bool) error {
	var err error
	if bounded {
		err = RevalidateBounded(installation)
	} else {
		err = Revalidate(installation)
	}
	if err != nil {
		return err
	}
	if info, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("native toolchain snapshot already exists: %s (%s)", destination, info.Mode())
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Join(destination, "bin"), 0o755); err != nil {
		return err
	}
	// Do not let a caller's umask silently make an artifact that the strict
	// verifier will reject. Snapshot modes are part of the closed identity-only
	// representation, so set them explicitly after creation.
	if err := os.Chmod(destination, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Join(destination, "bin"), 0o755); err != nil {
		return err
	}
	for _, binary := range installation.Manifest.Binaries {
		source := filepath.Join(installation.Bindir, binary.Name)
		target := filepath.Join(destination, filepath.FromSlash(binary.Path))
		if err := copyExact(source, target, binary); err != nil {
			return fmt.Errorf("snapshot native PostgreSQL executable %s: %w", binary.Name, err)
		}
	}
	content, err := json.MarshalIndent(installation.Manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileExclusive(filepath.Join(destination, ManifestName), append(content, '\n'), 0o644); err != nil {
		return err
	}
	if bounded {
		_, err = VerifySnapshotBounded(destination, installation.Manifest.Digest)
	} else {
		_, err = VerifySnapshot(destination, installation.Manifest.Digest)
	}
	return err
}

func VerifySnapshot(directory, expectedDigest string) (Manifest, error) {
	return verifySnapshot(directory, expectedDigest, false)
}

// VerifySnapshotBounded adds the A/A byte-work and no-hardlink invariants to
// the version-compatible native-toolchain/v1 structural verifier.
func VerifySnapshotBounded(directory, expectedDigest string) (Manifest, error) {
	return verifySnapshot(directory, expectedDigest, true)
}

func verifySnapshot(directory, expectedDigest string, bounded bool) (Manifest, error) {
	info, err := os.Lstat(directory)
	if err != nil || info.Mode() != os.ModeDir|0o755 {
		return Manifest{}, fmt.Errorf("native toolchain snapshot is missing or unsafe: %s", directory)
	}
	rootEntries, err := readDirectoryEntriesBounded(directory, 2)
	if err != nil {
		return Manifest{}, fmt.Errorf("inspect native toolchain snapshot root: %w", err)
	}
	if err := rejectUnexpectedEntries(directory, "", rootEntries, map[string]struct{}{
		ManifestName: {},
		"bin":        {},
	}); err != nil {
		return Manifest{}, err
	}
	manifestPath := filepath.Join(directory, ManifestName)
	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil || manifestInfo.Mode() != 0o644 || bounded && fileHasMultipleLinks(manifestInfo) {
		return Manifest{}, fmt.Errorf("native toolchain manifest is missing or unsafe")
	}
	binDirectory := filepath.Join(directory, "bin")
	binInfo, err := os.Lstat(binDirectory)
	if err != nil || binInfo.Mode() != os.ModeDir|0o755 {
		return Manifest{}, fmt.Errorf("native toolchain snapshot contains unexpected directory: bin")
	}
	binEntries, err := readDirectoryEntriesBounded(binDirectory, len(requiredExecutables))
	if err != nil {
		return Manifest{}, fmt.Errorf("inspect native toolchain snapshot bin directory: %w", err)
	}
	allowedBinaries := make(map[string]struct{}, len(requiredExecutables))
	for _, name := range requiredExecutables {
		allowedBinaries[name] = struct{}{}
	}
	if err := rejectUnexpectedEntries(binDirectory, "bin", binEntries, allowedBinaries); err != nil {
		return Manifest{}, err
	}
	content, err := readRegularFileBounded(manifestPath, manifestInfo, maxManifestBytes, bounded)
	if err != nil {
		return Manifest{}, fmt.Errorf("read native toolchain manifest: %w", err)
	}
	if err := rejectDuplicateKeys(content); err != nil {
		return Manifest{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("parse native toolchain manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return Manifest{}, fmt.Errorf("native toolchain manifest contains trailing JSON value")
		}
		return Manifest{}, fmt.Errorf("native toolchain manifest trailing JSON: %w", err)
	}
	if err := VerifyManifest(manifest); err != nil {
		return Manifest{}, err
	}
	if expectedDigest != "" && manifest.Digest != expectedDigest {
		return Manifest{}, fmt.Errorf("native toolchain manifest identity mismatch")
	}
	if bounded {
		if err := validateBoundedBinarySizes(manifest.Binaries); err != nil {
			return Manifest{}, err
		}
	}
	for _, binary := range manifest.Binaries {
		path := filepath.Join(directory, filepath.FromSlash(binary.Path))
		binaryInfo, err := os.Lstat(path)
		if err != nil || binaryInfo.Mode() != 0o644 || binaryInfo.Size() != binary.Size || bounded && fileHasMultipleLinks(binaryInfo) {
			return Manifest{}, fmt.Errorf("native toolchain snapshot binary is missing or unsafe: %s", binary.Path)
		}
		digest, err := digestRegularFilePinned(path, binaryInfo, binary.Size, bounded)
		if err != nil || digest != binary.Digest {
			return Manifest{}, fmt.Errorf("native toolchain snapshot binary digest mismatch: %s", binary.Path)
		}
	}
	return manifest, nil
}

func validateBoundedBinarySizes(binaries []Binary) error {
	var total int64
	for index, binary := range binaries {
		if binary.Size <= 0 || binary.Size > maxBinaryBytes {
			return fmt.Errorf("native toolchain binary size is outside the bounded A/A contract at position %d", index+1)
		}
		if binary.Size > maxTotalBinaryBytes-total {
			return fmt.Errorf("native toolchain total binary size exceeds the bounded A/A contract")
		}
		total += binary.Size
	}
	return nil
}

// readDirectoryEntriesBounded reads at most one entry beyond the closed
// directory contract. The caller uses that witness to report the unexpected
// entry without ever materializing an attacker-controlled directory listing.
func readDirectoryEntriesBounded(directory string, maxEntries int) ([]os.DirEntry, error) {
	before, err := os.Lstat(directory)
	if err != nil || before.Mode() != os.ModeDir|0o755 {
		return nil, fmt.Errorf("directory is missing or unsafe")
	}
	file, err := openReadOnlyNoFollow(directory)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || opened.Mode() != os.ModeDir|0o755 || !os.SameFile(before, opened) {
		_ = file.Close()
		return nil, fmt.Errorf("directory changed or is unsafe")
	}
	entries, readErr := file.ReadDir(maxEntries + 1)
	terminal, statErr := file.Stat()
	closeErr := file.Close()
	if readErr != nil && readErr != io.EOF {
		return nil, readErr
	}
	if statErr != nil || terminal.Mode() != os.ModeDir|0o755 || !os.SameFile(opened, terminal) {
		return nil, fmt.Errorf("directory changed while reading")
	}
	if closeErr != nil {
		return nil, closeErr
	}
	after, err := os.Lstat(directory)
	if err != nil || after.Mode() != os.ModeDir|0o755 || !os.SameFile(terminal, after) {
		return nil, fmt.Errorf("directory changed while reading")
	}
	return entries, nil
}

func rejectUnexpectedEntries(directory, prefix string, entries []os.DirEntry, allowed map[string]struct{}) error {
	for _, entry := range entries {
		if _, ok := allowed[entry.Name()]; ok {
			continue
		}
		relative := entry.Name()
		if prefix != "" {
			relative = filepath.ToSlash(filepath.Join(prefix, relative))
		}
		info, err := os.Lstat(filepath.Join(directory, entry.Name()))
		if err != nil {
			return fmt.Errorf("inspect unexpected native toolchain snapshot entry %s: %w", relative, err)
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("native toolchain snapshot contains symlink: %s", relative)
		case info.IsDir():
			return fmt.Errorf("native toolchain snapshot contains unexpected directory: %s", relative)
		case !info.Mode().IsRegular():
			return fmt.Errorf("native toolchain snapshot contains non-regular file: %s", relative)
		default:
			return fmt.Errorf("native toolchain snapshot contains unexpected file: %s", relative)
		}
	}
	if len(entries) > len(allowed) {
		return fmt.Errorf("native toolchain snapshot directory exceeds its closed entry limit")
	}
	return nil
}

func readRegularFileBounded(path string, before os.FileInfo, maxBytes int64, requireSingleLink bool) ([]byte, error) {
	if before.Size() < 0 || before.Size() > maxBytes {
		return nil, fmt.Errorf("file exceeds %d-byte limit", maxBytes)
	}
	file, err := openReadOnlyNoFollow(path)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if opened.Mode() != 0o644 || opened.Size() < 0 || opened.Size() > maxBytes || requireSingleLink && fileHasMultipleLinks(opened) || !os.SameFile(before, opened) {
		_ = file.Close()
		return nil, fmt.Errorf("file changed or is unsafe")
	}
	content, readErr := io.ReadAll(io.LimitReader(file, maxBytes+1))
	terminal, statErr := file.Stat()
	closeErr := file.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if int64(len(content)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d-byte limit", maxBytes)
	}
	if statErr != nil || terminal.Mode() != 0o644 || terminal.Size() != int64(len(content)) || requireSingleLink && fileHasMultipleLinks(terminal) || !os.SameFile(opened, terminal) {
		return nil, fmt.Errorf("file changed while reading")
	}
	after, err := os.Lstat(path)
	if err != nil || after.Mode() != 0o644 || after.Size() != int64(len(content)) || requireSingleLink && fileHasMultipleLinks(after) || !os.SameFile(terminal, after) {
		return nil, fmt.Errorf("file changed while reading")
	}
	return content, nil
}

func digestRegularFilePinned(path string, before os.FileInfo, expectedSize int64, requireSingleLink bool) (string, error) {
	file, err := openReadOnlyNoFollow(path)
	if err != nil {
		return "", err
	}
	opened, err := file.Stat()
	if err != nil || opened.Mode() != 0o644 || opened.Size() != expectedSize || requireSingleLink && fileHasMultipleLinks(opened) || !os.SameFile(before, opened) {
		_ = file.Close()
		return "", fmt.Errorf("file changed or is unsafe")
	}
	digest, size, digestErr := evidence.DigestReader(io.LimitReader(file, expectedSize))
	terminal, statErr := file.Stat()
	closeErr := file.Close()
	if digestErr != nil {
		return "", digestErr
	}
	if size != expectedSize {
		return "", fmt.Errorf("file size changed while digesting")
	}
	if statErr != nil || terminal.Mode() != 0o644 || terminal.Size() != expectedSize || requireSingleLink && fileHasMultipleLinks(terminal) || !os.SameFile(opened, terminal) {
		return "", fmt.Errorf("file changed while digesting")
	}
	if closeErr != nil {
		return "", closeErr
	}
	after, err := os.Lstat(path)
	if err != nil || after.Mode() != 0o644 || after.Size() != expectedSize || requireSingleLink && fileHasMultipleLinks(after) || !os.SameFile(terminal, after) {
		return "", fmt.Errorf("file changed while digesting")
	}
	return digest, nil
}

func digestExecutablePinned(path string, before os.FileInfo) (string, error) {
	file, err := openReadOnlyNoFollow(path)
	if err != nil {
		return "", err
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || opened.Mode().Perm()&0o111 == 0 || opened.Size() != before.Size() || opened.Mode() != before.Mode() || !os.SameFile(before, opened) {
		_ = file.Close()
		return "", fmt.Errorf("executable changed or is unsafe")
	}
	digest, size, digestErr := evidence.DigestReader(io.LimitReader(file, opened.Size()))
	terminal, statErr := file.Stat()
	closeErr := file.Close()
	if digestErr != nil {
		return "", digestErr
	}
	if size != opened.Size() {
		return "", fmt.Errorf("executable size changed while digesting")
	}
	if statErr != nil || terminal.Mode() != opened.Mode() || terminal.Size() != opened.Size() || !os.SameFile(opened, terminal) {
		return "", fmt.Errorf("executable changed while digesting")
	}
	if closeErr != nil {
		return "", closeErr
	}
	after, err := os.Lstat(path)
	if err != nil || after.Mode() != opened.Mode() || after.Size() != opened.Size() || !os.SameFile(terminal, after) {
		return "", fmt.Errorf("executable changed while digesting")
	}
	return digest, nil
}

func VerifyManifest(manifest Manifest) error {
	if manifest.SchemaVersion != SchemaVersion || manifest.ArtifactType != ArtifactType {
		return fmt.Errorf("unsupported native toolchain manifest schema or artifact type")
	}
	if manifest.SourceCommit != Unattested || manifest.BuildProvenance != Unattested {
		return fmt.Errorf("native toolchain source and build provenance must remain unattested")
	}
	if len(manifest.Binaries) != len(requiredExecutables) {
		return fmt.Errorf("native toolchain manifest requires exactly %d executables", len(requiredExecutables))
	}
	wantNames := append([]string(nil), requiredExecutables...)
	sort.Strings(wantNames)
	for index, binary := range manifest.Binaries {
		if binary.Name != wantNames[index] || binary.Path != filepath.ToSlash(filepath.Join("bin", binary.Name)) || !evidence.IsPortablePath(binary.Path) || !evidence.IsDigest(binary.Digest) || binary.Size <= 0 || !validVersion(binary.Version) {
			return fmt.Errorf("invalid native toolchain binary identity at position %d", index+1)
		}
	}
	digest, err := manifestDigest(manifest)
	if err != nil || digest != manifest.Digest {
		return fmt.Errorf("native toolchain manifest digest mismatch")
	}
	return nil
}

func observeVersion(path string) (string, error) {
	return runVersionProbe(path, false)
}

func observeVersionBounded(path string) (string, error) {
	return runVersionProbe(path, true)
}

func runVersionProbe(path string, bounded bool) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, path, "--version")
	var (
		output []byte
		err    error
	)
	if bounded {
		buffer := &boundedOutput{limit: maxVersionProbeBytes}
		command.Stdout = buffer
		command.Stderr = buffer
		err = command.Run()
		output = buffer.Bytes()
		if buffer.overflow {
			return "", fmt.Errorf("version output exceeds the bounded probe limit")
		}
	} else {
		output, err = command.CombinedOutput()
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("version command timed out")
	}
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(output))
	if !validVersion(version) {
		return "", fmt.Errorf("version output is empty, multiline, or too large")
	}
	return version, nil
}

type boundedOutput struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (output *boundedOutput) Write(content []byte) (int, error) {
	written := len(content)
	remaining := output.limit - output.Len()
	if remaining < len(content) {
		output.overflow = true
		if remaining < 0 {
			remaining = 0
		}
		content = content[:remaining]
	}
	_, _ = output.Buffer.Write(content)
	return written, nil
}

func validVersion(version string) bool {
	return version != "" && utf8.ValidString(version) && utf8.RuneCountInString(version) <= maxVersionCodePoints && !strings.ContainsAny(version, "\r\n\x00")
}

func manifestDigest(manifest Manifest) (string, error) {
	copy := manifest
	copy.Digest = ""
	content, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

func copyExact(source, destination string, expected Binary) error {
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("source changed type or permissions")
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		_ = input.Close()
		return err
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		_ = input.Close()
		return err
	}
	if err := output.Chmod(0o644); err != nil {
		_ = input.Close()
		_ = output.Close()
		return err
	}
	_, copyErr := io.Copy(output, input)
	inputCloseErr := input.Close()
	outputCloseErr := output.Close()
	if copyErr != nil || inputCloseErr != nil || outputCloseErr != nil {
		return fmt.Errorf("copy failed: %v", []error{copyErr, inputCloseErr, outputCloseErr})
	}
	copiedInfo, err := os.Lstat(destination)
	if err != nil || copiedInfo.Size() != expected.Size {
		return fmt.Errorf("copied size mismatch")
	}
	digest, err := evidence.DigestFile(destination)
	if err != nil || digest != expected.Digest {
		return fmt.Errorf("copied digest mismatch")
	}
	currentDigest, err := evidence.DigestFile(source)
	if err != nil || currentDigest != expected.Digest {
		return fmt.Errorf("source changed while snapshotting")
	}
	return nil
}

func writeFileExclusive(path string, content []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	_, writeErr := file.Write(content)
	return errorsJoin(writeErr, file.Close())
}

func errorsJoin(errors ...error) error {
	var messages []string
	for _, err := range errors {
		if err != nil {
			messages = append(messages, err.Error())
		}
	}
	if len(messages) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(messages, "; "))
}

func rejectDuplicateKeys(content []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	if err := consumeJSONValue(decoder); err != nil {
		return err
	}
	if token, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected trailing JSON token %v", token)
		}
		return err
	}
	return nil
}

func consumeJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		seen := map[string]struct{}{}
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("JSON object key is not a string")
			}
			if _, exists := seen[key]; exists {
				return fmt.Errorf("duplicate JSON object key %q", key)
			}
			seen[key] = struct{}{}
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return fmt.Errorf("invalid JSON object closing token")
		}
	case '[':
		for decoder.More() {
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return fmt.Errorf("invalid JSON array closing token")
		}
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delimiter)
	}
	return nil
}
