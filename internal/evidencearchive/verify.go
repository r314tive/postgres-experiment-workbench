// Package evidencearchive opens workbench tar.gz evidence in a temporary
// private directory for a required-inventory verifier. It never restores an
// archive into an existing tree or uses archive-supplied links or permissions.
package evidencearchive

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

type limits struct {
	compressed, expanded, file  int64
	entries, depth, path, names int
}

// Keep the cost of accepting an unknown archive smaller than that of
// checking an already extracted, operator-managed evidence directory.
var archiveLimits = limits{
	compressed: 256 << 20, expanded: 1 << 30, file: 256 << 20,
	entries: 65536, depth: 64, path: 4096, names: 16 << 20,
}

// Verify calls verifyRoot once, after checking the complete container. The
// callback receives an absolute directory valid only for the duration of the
// call. Callers must defer reporting success until Verify itself returns nil.
func Verify(path string, verifyRoot func(string) error) error {
	return verify(path, verifyRoot, archiveLimits)
}

func verify(path string, verifyRoot func(string) error, budget limits) (err error) {
	if verifyRoot == nil {
		return errors.New("evidence archive requires a bundle verifier")
	}
	before, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > budget.compressed {
		return fmt.Errorf("evidence archive must be a regular non-symlink file of 1 to %d bytes", budget.compressed)
	}
	input, err := openArchive(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, input.Close()) }()
	confirm := func() error {
		for _, stat := range []func() (os.FileInfo, error){input.Stat, func() (os.FileInfo, error) { return os.Lstat(path) }} {
			now, err := stat()
			if err != nil || !os.SameFile(before, now) || now.Mode() != before.Mode() ||
				now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
				return errors.New("evidence archive changed during verification")
			}
		}
		return nil
	}
	if err := confirm(); err != nil {
		return err
	}
	parent, err := filepath.Abs(os.TempDir())
	if err != nil {
		return err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, "pgworkbench-verify-*")
	if err != nil {
		return err
	}
	created, err := os.Lstat(stage)
	if err != nil || !created.IsDir() || created.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("cannot confirm private archive staging directory %q", stage)
	}
	defer func() {
		// If another local process has moved the private directory, the
		// replacement at the old name is not ours to delete.
		current, inspectErr := os.Lstat(stage)
		if inspectErr != nil || !os.SameFile(created, current) {
			err = errors.Join(err, fmt.Errorf("private archive staging directory %q changed before cleanup", stage))
			return
		}
		if cleanupErr := os.RemoveAll(stage); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("remove private archive staging directory: %w", cleanupErr))
		}
	}()
	root, err := extract(input, before.Size(), stage, budget)
	if err != nil {
		return fmt.Errorf("invalid evidence archive: %w", err)
	}
	if err := confirm(); err != nil {
		return err
	}
	if err := verifyRoot(root); err != nil {
		return err
	}
	return confirm()
}

func extract(input io.Reader, size int64, stage string, budget limits) (string, error) {
	// A byte reader preserves the exact gzip member boundary. Read one byte
	// beyond each budget so a limit cannot masquerade as an ordinary EOF.
	source := &io.LimitedReader{R: input, N: size + 1}
	buffered := bufio.NewReader(source)
	gz, err := gzip.NewReader(buffered)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	gz.Multistream(false)
	expanded := &io.LimitedReader{R: gz, N: budget.expanded + 1}
	var frame headerFrame
	tr := tar.NewReader(io.TeeReader(expanded, &frame))
	tree := archiveTree{stage: stage, budget: budget, directories: make(map[string]bool)}
	var padding int
	for {
		frame.capture = true
		frame.Reset()
		h, err := tr.Next()
		frame.capture = false
		if err == io.EOF {
			// archive/tar also accepts missing end blocks and a single end
			// block. Both producers always emit exactly two zero blocks.
			if !bytes.Equal(frame.Bytes(), make([]byte, padding+1024)) {
				return "", errors.New("missing or malformed tar end blocks")
			}
			break
		}
		if err != nil {
			return "", err
		}
		if h.Size < 0 || h.Size > budget.file || h.Size > expanded.N-1 {
			return "", fmt.Errorf("entry exceeds file or expanded archive size limit (%d and %d bytes)", budget.file, budget.expanded)
		}
		if err := frame.validate(h, padding); err != nil {
			return "", err
		}
		if err := tree.add(h, tr); err != nil {
			return "", err
		}
		padding = int((512 - h.Size%512) % 512)
	}
	if !tree.hasFile {
		return "", errors.New("archive must contain files below one directory")
	}
	// Reading to the actual gzip EOF verifies the checksum and length.
	if n, err := expanded.Read(make([]byte, 1)); n != 0 || err != io.EOF || expanded.N == 0 {
		return "", errors.New("invalid gzip checksum, expanded size or trailing tar data")
	}
	if _, err := buffered.ReadByte(); err != io.EOF || source.N != 1 {
		return "", errors.New("trailing bytes or additional gzip member")
	}
	return filepath.Join(stage, tree.root), nil
}

// Capture only the framing consumed by Next, never the file contents.
// Bounding this separately limits hidden PAX headers and sparse maps.
type headerFrame struct {
	bytes.Buffer
	capture bool
}

func (f *headerFrame) Write(p []byte) (int, error) {
	if !f.capture {
		return len(p), nil
	}
	if f.Len()+len(p) > 8192 {
		return 0, errors.New("tar metadata exceeds 8192 bytes")
	}
	return f.Buffer.Write(p)
}

func (f *headerFrame) validate(h *tar.Header, padding int) error {
	if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
		return errors.New("only directories and regular files are supported")
	}
	if h.Uname != h.Gname || (h.Uname != "" && h.Uname != "root") {
		return errors.New("unexpected workbench tar owner")
	}
	if h.Typeflag == tar.TypeDir {
		if h.Size != 0 || h.Mode != 0o755 || !strings.HasSuffix(h.Name, "/") {
			return errors.New("expected a 0755 directory with no content")
		}
	} else if h.Mode != 0o644 {
		return errors.New("expected a 0644 regular file")
	}
	// Re-encode just the fields emitted by the two workbench writers.
	// This accepts their PAX path extensions while rejecting hidden headers,
	// alternate names, link targets, sparse data and nonzero file padding.
	var expected bytes.Buffer
	expected.Write(make([]byte, padding))
	w := tar.NewWriter(&expected)
	err := w.WriteHeader(&tar.Header{
		Name: h.Name, Typeflag: h.Typeflag, Format: tar.FormatPAX,
		Mode: h.Mode, Size: h.Size, ModTime: h.ModTime, Uname: h.Uname, Gname: h.Gname,
	})
	if err != nil || !bytes.Equal(f.Bytes(), expected.Bytes()) {
		return errors.New("unexpected workbench tar header or padding")
	}
	return nil
}

type archiveTree struct {
	stage, root           string
	budget                limits
	directories           map[string]bool
	explicitDirs, hasFile bool
}

func (t *archiveTree) add(h *tar.Header, content io.Reader) error {
	dir := h.Typeflag == tar.TypeDir
	name := strings.TrimSuffix(h.Name, "/")
	if len(name) > t.budget.path || !utf8.ValidString(name) || !evidence.IsPortablePath(name) || strings.Count(name, "/") >= t.budget.depth {
		return errors.New("unsafe, overlong or excessively deep evidence path")
	}
	top, _, below := strings.Cut(name, "/")
	if t.root == "" {
		t.root, t.explicitDirs = top, dir
	}
	if top != t.root || (!dir && !below) || (dir && !t.explicitDirs) {
		return errors.New("expected one top-level directory and consistent directory entries")
	}
	// Run archives omit directory headers. Study archives list all parents
	// before their children. Never accept a pre-existing path on disk as a
	// new directory, including aliases on case-insensitive filesystems.
	for i := 0; i < len(name); i++ {
		if name[i] != '/' || t.directories[name[:i]] {
			continue
		}
		if t.explicitDirs {
			return errors.New("missing explicit parent directory")
		}
		if err := t.mkdir(name[:i]); err != nil {
			return err
		}
	}
	if dir {
		return t.mkdir(name)
	}
	if err := t.reserve(name); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(t.stage, filepath.FromSlash(name)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(file, content, h.Size)
	err = errors.Join(copyErr, file.Chmod(0o644), file.Close())
	t.hasFile = true
	return err
}

func (t *archiveTree) reserve(name string) error {
	if t.budget.entries == 0 || len(name) > t.budget.names {
		return errors.New("archive exceeds entry count or aggregate path limit")
	}
	t.budget.entries--
	t.budget.names -= len(name)
	return nil
}

func (t *archiveTree) mkdir(name string) error {
	if err := t.reserve(name); err != nil {
		return err
	}
	path := filepath.Join(t.stage, filepath.FromSlash(name))
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	t.directories[name] = true
	return os.Chmod(path, 0o755)
}
