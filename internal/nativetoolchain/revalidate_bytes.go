package nativetoolchain

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

// RevalidateBytesBounded checks a previously trusted manifest without running
// any executable, including version probes. Its caller must establish the
// expected manifest independently before admitting the installation.
func RevalidateBytesBounded(installation Installation) error {
	if err := VerifyManifest(installation.Manifest); err != nil {
		return err
	}
	if err := validateBoundedBinarySizes(installation.Manifest.Binaries); err != nil {
		return err
	}
	if installation.Bindir == "" || !filepath.IsAbs(installation.Bindir) || filepath.Clean(installation.Bindir) != installation.Bindir {
		return fmt.Errorf("native PostgreSQL bindir must be a clean absolute path")
	}
	info, err := os.Lstat(installation.Bindir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("native PostgreSQL bindir must be a real directory")
	}
	for _, binary := range installation.Manifest.Binaries {
		if err := transferExpectedExecutable(filepath.Join(installation.Bindir, binary.Name), binary, io.Discard); err != nil {
			return fmt.Errorf("native PostgreSQL toolchain byte identity changed at %s: %w", binary.Name, err)
		}
	}
	return nil
}

// SnapshotBytesBounded retains the expected byte identity without executing
// the source installation. It leaves the legacy snapshot/probe API unchanged.
func SnapshotBytesBounded(installation Installation, destination string) error {
	if err := RevalidateBytesBounded(installation); err != nil {
		return err
	}
	if _, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("native toolchain snapshot already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(destination, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(destination, 0o755); err != nil {
		return err
	}
	bin := filepath.Join(destination, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return err
	}
	for _, binary := range installation.Manifest.Binaries {
		file, err := os.OpenFile(filepath.Join(destination, filepath.FromSlash(binary.Path)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		copyErr := transferExpectedExecutable(filepath.Join(installation.Bindir, binary.Name), binary, file)
		modeErr := file.Chmod(0o644)
		closeErr := file.Close()
		if err := errorsJoin(copyErr, modeErr, closeErr); err != nil {
			return err
		}
	}
	content, err := json.MarshalIndent(installation.Manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileExclusive(filepath.Join(destination, ManifestName), append(content, '\n'), 0o644); err != nil {
		return err
	}
	if _, err := VerifySnapshotBounded(destination, installation.Manifest.Digest); err != nil {
		return err
	}
	return RevalidateBytesBounded(installation)
}

func transferExpectedExecutable(path string, binary Binary, output io.Writer) error {
	before, err := os.Lstat(path)
	if err != nil {
		return err
	}
	valid := func(info os.FileInfo) bool {
		return info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 && info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0 && !fileHasMultipleLinks(info) && info.Size() == binary.Size
	}
	if !valid(before) {
		return fmt.Errorf("executable has unexpected size, type, mode or link count")
	}
	file, err := openReadOnlyNoFollow(path)
	if err != nil {
		return err
	}
	opened, err := file.Stat()
	if err != nil || !valid(opened) || !os.SameFile(before, opened) {
		_ = file.Close()
		return fmt.Errorf("executable changed before reading")
	}
	digest, size, readErr := evidence.DigestReader(io.TeeReader(io.LimitReader(file, binary.Size+1), output))
	terminal, statErr := file.Stat()
	closeErr := file.Close()
	if err := errorsJoin(readErr, statErr, closeErr); err != nil {
		return err
	}
	if size != binary.Size || digest != binary.Digest || !valid(terminal) || !os.SameFile(opened, terminal) {
		return fmt.Errorf("executable bytes differ from the expected manifest")
	}
	after, err := os.Lstat(path)
	if err != nil || !valid(after) || !os.SameFile(opened, after) {
		return fmt.Errorf("executable changed while reading")
	}
	return nil
}
