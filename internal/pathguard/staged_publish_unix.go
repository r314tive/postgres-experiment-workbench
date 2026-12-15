//go:build darwin || linux

package pathguard

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Archives may exceed the source tree by compression/framing overhead. Keep
// the streaming publisher bounded above the bundle's 2 TiB source ceiling.
const maxStagedPublicationBytes = int64(3 << 40)

type stagedPublishOperations struct {
	link          func(int, string, string) error
	unlink        func(int, string) error
	syncDirectory func(*os.File) error
	afterPin      func() error
	afterCopy     func() error
	afterLink     func() error
}

func systemStagedPublishOperations() stagedPublishOperations {
	return stagedPublishOperations{link: stagedLinkAt, unlink: stagedUnlinkAt, syncDirectory: func(f *os.File) error { return f.Sync() }}
}

func publishStagedFileOutside(sourceRoot, stagedPath, destination, expectedDigest string, expectedSize int64) (FilePublication, error) {
	return publishStagedFileOutsideWithOperations(sourceRoot, stagedPath, destination, expectedDigest, expectedSize, systemStagedPublishOperations())
}

func publishStagedFileOutsideWithOperations(sourceRoot, stagedPath, destination, expectedDigest string, expectedSize int64, operations stagedPublishOperations) (result FilePublication, returnErr error) {
	if expectedSize <= 0 || expectedSize > maxStagedPublicationBytes || !validStagedPublicationDigest(expectedDigest) || stagedPath == "" || destination == "" {
		return FilePublication{}, fmt.Errorf("staged publication requires bounded expected bytes, a lowercase SHA-256 digest and source/destination paths")
	}
	source, err := canonicalDirectory(sourceRoot, "immutable source directory")
	if err != nil {
		return FilePublication{}, err
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return FilePublication{}, err
	}
	output, err := PrepareNewOutputOutside(source, destination, 0o755)
	if err != nil {
		return FilePublication{}, err
	}
	parentPath := filepath.Dir(output)
	parent, err := openStagedPublicationDirectory(parentPath)
	if err != nil {
		return FilePublication{}, err
	}
	committed := false
	defer func() {
		if closeErr := parent.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close pinned publication directory: %w", closeErr))
		}
		if returnErr != nil {
			result = FilePublication{}
			if committed {
				returnErr = &FilePublicationCommittedError{Output: output, Digest: expectedDigest, Err: returnErr}
			}
		}
	}()
	confirmLocation := func() error {
		currentSource, err := os.Stat(source)
		if err != nil || !os.SameFile(sourceInfo, currentSource) {
			return fmt.Errorf("immutable source directory changed identity")
		}
		if err := confirmStagedPublicationDirectory(parent, parentPath); err != nil {
			return err
		}
		resolved, err := ResolveOutputOutside(source, output)
		if err != nil {
			return err
		}
		if resolved != output {
			return fmt.Errorf("publication destination changed its canonical path")
		}
		return nil
	}
	if operations.afterPin != nil {
		if err := operations.afterPin(); err != nil {
			return FilePublication{}, err
		}
	}
	if err := confirmLocation(); err != nil {
		return FilePublication{}, err
	}
	input, err := openStagedPublicationInput(stagedPath)
	if err != nil {
		return FilePublication{}, err
	}
	defer func() {
		if err := input.Close(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close verified input: %w", err))
		}
	}()
	inputInfo, err := input.Stat()
	if err != nil || !canonicalStagedPublicationFile(inputInfo, 1, expectedSize) {
		return FilePublication{}, fmt.Errorf("staged input must be a single-link regular 0644 file of the expected size")
	}
	if err := confirmLocation(); err != nil {
		return FilePublication{}, err
	}
	name, staged, err := createStagedPublicationAt(int(parent.Fd()))
	if err != nil {
		return FilePublication{}, err
	}
	present := true
	cleanup := func() error {
		if !present {
			return nil
		}
		// Remove only our reserved inode. If another writer replaced its
		// temporary name, do not remove that writer's entry.
		entry, err := openStagedPublicationEntry(parent, name)
		if errors.Is(err, syscall.ENOENT) {
			present = false
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspect owned publication staging name: %w", err)
		}
		ownedInfo, ownedErr := staged.Stat()
		entryInfo, entryErr := entry.Stat()
		closeErr := entry.Close()
		if ownedErr != nil || entryErr != nil || closeErr != nil || !os.SameFile(ownedInfo, entryInfo) {
			return fmt.Errorf("publication staging name no longer identifies the owned inode")
		}
		if err := operations.unlink(int(parent.Fd()), name); err != nil {
			return fmt.Errorf("remove owned publication staging name: %w", err)
		}
		present = false
		return nil
	}
	defer func() {
		cleanupErr := cleanup()
		closeErr := staged.Close()
		returnErr = errors.Join(returnErr, cleanupErr, closeErr)
	}()
	count, digest, err := streamStagedPublication(staged, input, expectedSize)
	if err != nil {
		return FilePublication{}, fmt.Errorf("copy publication bytes: %w", err)
	}
	if count != expectedSize || digest != expectedDigest {
		return FilePublication{}, fmt.Errorf("copied publication bytes do not match their expected size and digest")
	}
	currentInput, err := input.Stat()
	if err != nil || !canonicalStagedPublicationFile(currentInput, 1, expectedSize) || !os.SameFile(inputInfo, currentInput) {
		return FilePublication{}, fmt.Errorf("verified staged input changed during copying")
	}
	if err := staged.Chmod(0o644); err != nil {
		return FilePublication{}, err
	}
	if err := staged.Sync(); err != nil {
		return FilePublication{}, err
	}
	stagedInfo, err := staged.Stat()
	if err != nil || !canonicalStagedPublicationFile(stagedInfo, 1, expectedSize) {
		return FilePublication{}, fmt.Errorf("publication staging inode is not canonical")
	}
	if err := confirmStagedPublicationBytes(staged, expectedDigest, expectedSize); err != nil {
		return FilePublication{}, err
	}
	if operations.afterCopy != nil {
		if err := operations.afterCopy(); err != nil {
			return FilePublication{}, err
		}
	}
	if err := confirmLocation(); err != nil {
		return FilePublication{}, err
	}
	if err := confirmStagedPublicationEntry(parent, name, stagedInfo, expectedDigest, expectedSize, 1); err != nil {
		return FilePublication{}, err
	}
	if err := operations.link(int(parent.Fd()), name, filepath.Base(output)); err != nil {
		if errors.Is(err, syscall.EEXIST) {
			return FilePublication{}, fmt.Errorf("%w: %s", ErrOutputExists, output)
		}
		return FilePublication{}, fmt.Errorf("publish verified file exclusively: %w", err)
	}
	committed = true
	if err := cleanup(); err != nil {
		return FilePublication{}, err
	}
	if err := operations.syncDirectory(parent); err != nil {
		return FilePublication{}, fmt.Errorf("sync pinned publication directory: %w", err)
	}
	if operations.afterLink != nil {
		if err := operations.afterLink(); err != nil {
			return FilePublication{}, err
		}
	}
	if err := confirmStagedPublicationEntry(parent, filepath.Base(output), stagedInfo, expectedDigest, expectedSize, 1); err != nil {
		return FilePublication{}, err
	}
	if err := confirmLocation(); err != nil {
		return FilePublication{}, err
	}
	return FilePublication{Output: output, Digest: expectedDigest, Bytes: expectedSize}, nil
}

func validStagedPublicationDigest(digest string) bool {
	if len(digest) != 71 || !strings.HasPrefix(digest, "sha256:") {
		return false
	}
	decoded, err := hex.DecodeString(digest[7:])
	return err == nil && hex.EncodeToString(decoded) == digest[7:]
}

func openStagedPublicationDirectory(path string) (*os.File, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("publication parent must be a real directory")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		_ = file.Close()
		return nil, fmt.Errorf("publication parent changed while opening")
	}
	return file, nil
}

func confirmStagedPublicationDirectory(directory *os.File, path string) error {
	opened, err := directory.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, current) {
		return fmt.Errorf("publication parent path no longer identifies the pinned directory")
	}
	return nil
}

func openStagedPublicationInput(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open staged publication input: %w", err)
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openStagedPublicationEntry(directory *os.File, name string) (*os.File, error) {
	if name == "" || filepath.Base(name) != name || name == "." || name == ".." {
		return nil, fmt.Errorf("publication entry must be a basename")
	}
	fd, err := stagedOpenAt(int(directory.Fd()), name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func createStagedPublicationAt(directoryFD int) (string, *os.File, error) {
	for attempt := 0; attempt < 64; attempt++ {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", nil, err
		}
		name := ".pgworkbench-publish-" + hex.EncodeToString(nonce[:])
		fd, err := stagedOpenAt(directoryFD, name, syscall.O_RDWR|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
		if errors.Is(err, syscall.EEXIST) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		return name, os.NewFile(uintptr(fd), name), nil
	}
	return "", nil, fmt.Errorf("could not reserve an exclusive publication staging name")
}

func canonicalStagedPublicationFile(info os.FileInfo, links uint64, size int64) bool {
	if info == nil || info.Mode() != 0o644 || !info.Mode().IsRegular() || info.Size() != size {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(stat.Nlink) == links
}

func streamStagedPublication(output io.Writer, input io.Reader, size int64) (int64, string, error) {
	hash := sha256.New()
	count, err := io.Copy(io.MultiWriter(output, hash), io.LimitReader(input, size+1))
	return count, "sha256:" + hex.EncodeToString(hash.Sum(nil)), err
}

func confirmStagedPublicationBytes(file *os.File, digest string, size int64) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	count, actual, err := streamStagedPublication(io.Discard, file, size)
	if err != nil || count != size || actual != digest {
		return fmt.Errorf("publication bytes differ from the verified staged file")
	}
	return nil
}

func confirmStagedPublicationEntry(directory *os.File, name string, owned os.FileInfo, digest string, size int64, links uint64) error {
	return confirmStagedPublicationEntryWithHook(directory, name, owned, digest, size, links, nil)
}

func confirmStagedPublicationEntryWithHook(directory *os.File, name string, owned os.FileInfo, digest string, size int64, links uint64, afterHash func() error) error {
	file, err := openStagedPublicationEntry(directory, name)
	if err != nil {
		return err
	}
	info, statErr := file.Stat()
	var confirmErr error
	if statErr != nil || !canonicalStagedPublicationFile(info, links, size) || !os.SameFile(owned, info) {
		confirmErr = fmt.Errorf("publication entry does not identify the canonical owned inode")
	} else {
		confirmErr = confirmStagedPublicationBytes(file, digest, size)
	}
	if confirmErr == nil && afterHash != nil {
		confirmErr = afterHash()
	}
	if confirmErr == nil {
		after, err := file.Stat()
		if err != nil || !canonicalStagedPublicationFile(after, links, size) || !os.SameFile(owned, after) || !after.ModTime().Equal(info.ModTime()) {
			confirmErr = fmt.Errorf("publication inode changed during byte confirmation")
		}
	}
	if confirmErr == nil {
		// The first descriptor pins the original inode until this second
		// open checks that the published name still resolves to that inode.
		current, err := openStagedPublicationEntry(directory, name)
		if err != nil {
			confirmErr = fmt.Errorf("publication name changed during byte confirmation: %w", err)
		} else {
			currentInfo, statErr := current.Stat()
			if statErr != nil || !canonicalStagedPublicationFile(currentInfo, links, size) || !os.SameFile(owned, currentInfo) || !currentInfo.ModTime().Equal(info.ModTime()) {
				confirmErr = fmt.Errorf("publication name no longer identifies the confirmed inode")
			}
			confirmErr = errors.Join(confirmErr, current.Close())
		}
	}
	return errors.Join(confirmErr, file.Close())
}
