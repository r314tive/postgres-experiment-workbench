//go:build darwin || linux

package pathguard

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

type stagedPublicationFixture struct {
	source, staged, output string
	content                []byte
	digest                 string
}

func newStagedPublicationFixture(t *testing.T) stagedPublicationFixture {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "immutable-source")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "sentinel"), []byte("immutable"), 0o644); err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("verified compressed archive bytes\n"), 10000)
	staged := filepath.Join(dir, "private-staged.tar.gz")
	if err := os.WriteFile(staged, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(staged, 0o644); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(content)
	return stagedPublicationFixture{source: source, staged: staged, output: filepath.Join(dir, "publish", "bundle.tar.gz"), content: content, digest: "sha256:" + hex.EncodeToString(hash[:])}
}

func (f stagedPublicationFixture) publish(operations stagedPublishOperations) (FilePublication, error) {
	return publishStagedFileOutsideWithOperations(f.source, f.staged, f.output, f.digest, int64(len(f.content)), operations)
}

func TestStagedPublicationExactBytesAndExclusiveOutput(t *testing.T) {
	f := newStagedPublicationFixture(t)
	before, err := os.Stat(f.staged)
	if err != nil {
		t.Fatal(err)
	}
	result, err := PublishStagedFileOutside(f.source, f.staged, f.output, f.digest, int64(len(f.content)))
	if err != nil || result.Output != f.output || result.Digest != f.digest || result.Bytes != int64(len(f.content)) {
		t.Fatalf("publication=%+v err=%v", result, err)
	}
	actual, err := os.ReadFile(f.output)
	if err != nil || !bytes.Equal(actual, f.content) {
		t.Fatalf("published bytes differ: %v", err)
	}
	info, err := os.Stat(f.output)
	if err != nil || !canonicalStagedPublicationFile(info, 1, int64(len(f.content))) || os.SameFile(before, info) {
		t.Fatalf("published file is not a canonical independent inode: %v", err)
	}
	after, err := os.Stat(f.staged)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("staged input changed: %v", err)
	}
	if _, err := f.publish(systemStagedPublishOperations()); !errors.Is(err, ErrOutputExists) {
		t.Fatalf("existing output was not rejected: %v", err)
	}
	assertStagedPublicationSourceUnchanged(t, f)
	assertNoStagedPublicationNames(t, filepath.Dir(f.output))
}

func TestStagedPublicationRejectsInvalidInputs(t *testing.T) {
	for _, name := range []string{"wrong digest", "wrong size", "zero size", "oversize", "uppercase digest", "empty destination", "input symlink", "input hardlink", "input FIFO", "input directory", "input mode", "input missing", "output source", "output source child", "output source alias", "existing symlink"} {
		t.Run(name, func(t *testing.T) {
			f := newStagedPublicationFixture(t)
			digest, size := f.digest, int64(len(f.content))
			source, staged, output := f.source, f.staged, f.output
			switch name {
			case "wrong digest":
				digest = "sha256:" + strings.Repeat("0", 64)
			case "wrong size":
				size++
			case "zero size":
				size = 0
			case "oversize":
				size = maxStagedPublicationBytes + 1
			case "uppercase digest":
				digest = strings.ToUpper(digest)
			case "empty destination":
				output = ""
			case "input symlink":
				staged = f.staged + "-link"
				if err := os.Symlink(f.staged, staged); err != nil {
					t.Fatal(err)
				}
			case "input hardlink":
				if err := os.Link(f.staged, f.staged+"-linked"); err != nil {
					t.Fatal(err)
				}
			case "input FIFO":
				staged = f.staged + "-fifo"
				if err := syscall.Mkfifo(staged, 0o644); err != nil {
					t.Fatal(err)
				}
			case "input directory":
				staged = f.source
			case "input mode":
				if err := os.Chmod(f.staged, 0o600); err != nil {
					t.Fatal(err)
				}
			case "input missing":
				staged += "-missing"
			case "output source":
				output = source
			case "output source child":
				output = filepath.Join(source, "new", "bundle.tar.gz")
			case "output source alias":
				alias := source + "-alias"
				if err := os.Symlink(source, alias); err != nil {
					t.Fatal(err)
				}
				output = filepath.Join(alias, "new", "bundle.tar.gz")
			case "existing symlink":
				if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(source, "sentinel"), output); err != nil {
					t.Fatal(err)
				}
			}
			result, err := PublishStagedFileOutside(source, staged, output, digest, size)
			var committed *FilePublicationCommittedError
			if err == nil || !reflect.DeepEqual(result, FilePublication{}) || errors.As(err, &committed) {
				t.Fatalf("invalid input returned result=%+v err=%v", result, err)
			}
			assertStagedPublicationSourceUnchanged(t, f)
			if name != "existing symlink" {
				if _, err := os.Lstat(f.output); !os.IsNotExist(err) {
					t.Fatalf("invalid input published output: %v", err)
				}
			}
			if _, err := os.Stat(filepath.Dir(f.output)); err == nil {
				assertNoStagedPublicationNames(t, filepath.Dir(f.output))
			}
		})
	}
}

func TestStagedPublicationParentRebindingCannotRedirectWrites(t *testing.T) {
	for _, phase := range []string{"after pin", "after copy", "during link", "after link"} {
		t.Run(phase, func(t *testing.T) {
			f := newStagedPublicationFixture(t)
			parent := filepath.Dir(f.output)
			retained := parent + "-retained"
			rebind := func() error {
				if err := os.Rename(parent, retained); err != nil {
					return err
				}
				return os.Symlink(f.source, parent)
			}
			operations := systemStagedPublishOperations()
			switch phase {
			case "after pin":
				operations.afterPin = rebind
			case "after copy":
				operations.afterCopy = rebind
			case "during link":
				operations.link = func(fd int, old, new string) error {
					if err := rebind(); err != nil {
						return err
					}
					return stagedLinkAt(fd, old, new)
				}
			case "after link":
				operations.afterLink = rebind
			}
			result, err := f.publish(operations)
			var committed *FilePublicationCommittedError
			wantCommitted := phase == "during link" || phase == "after link"
			if err == nil || !reflect.DeepEqual(result, FilePublication{}) || errors.As(err, &committed) != wantCommitted {
				t.Fatalf("rebound output returned result=%+v committed=%t err=%v", result, errors.As(err, &committed), err)
			}
			if wantCommitted {
				if committed.Output != f.output || committed.Digest != f.digest {
					t.Fatalf("committed identity lost: %+v", committed)
				}
				got, readErr := os.ReadFile(filepath.Join(retained, filepath.Base(f.output)))
				if readErr != nil || !bytes.Equal(got, f.content) {
					t.Fatalf("committed output not confined to pinned retained parent: %v", readErr)
				}
			}
			assertStagedPublicationSourceUnchanged(t, f)
			assertNoStagedPublicationNames(t, retained)
		})
	}
}

func TestStagedPublicationCollisionDuringCopyPreservesWinner(t *testing.T) {
	f := newStagedPublicationFixture(t)
	winner := []byte("other writer's output")
	operations := systemStagedPublishOperations()
	operations.afterCopy = func() error { return os.WriteFile(f.output, winner, 0o644) }
	result, err := f.publish(operations)
	var committed *FilePublicationCommittedError
	if !errors.Is(err, ErrOutputExists) || errors.As(err, &committed) || !reflect.DeepEqual(result, FilePublication{}) {
		t.Fatalf("collision returned result=%+v err=%v", result, err)
	}
	got, err := os.ReadFile(f.output)
	if err != nil || !bytes.Equal(got, winner) {
		t.Fatalf("winner overwritten: %v", err)
	}
	assertNoStagedPublicationNames(t, filepath.Dir(f.output))
}

func TestStagedPublicationPostCommitFaultNeverReportsSuccess(t *testing.T) {
	for _, fault := range []string{"directory sync", "cleanup", "replacement same bytes", "replacement other bytes", "removed output", "hardlink", "mode", "same inode byte mutation"} {
		t.Run(fault, func(t *testing.T) {
			f := newStagedPublicationFixture(t)
			operations := systemStagedPublishOperations()
			if fault == "directory sync" {
				operations.syncDirectory = func(*os.File) error { return errors.New("injected directory sync failure") }
			} else if fault == "cleanup" {
				operations.unlink = func(int, string) error { return errors.New("injected cleanup failure") }
			} else {
				operations.afterLink = func() error {
					switch fault {
					case "replacement same bytes", "replacement other bytes":
						if err := os.Rename(f.output, f.output+"-retained"); err != nil {
							return err
						}
						content := f.content
						if fault == "replacement other bytes" {
							content = []byte("replacement belongs to another writer")
						}
						return os.WriteFile(f.output, content, 0o644)
					case "removed output":
						return os.Remove(f.output)
					case "hardlink":
						return os.Link(f.output, f.output+"-linked")
					case "mode":
						return os.Chmod(f.output, 0o600)
					case "same inode byte mutation":
						return os.WriteFile(f.output, bytes.Repeat([]byte{'x'}, len(f.content)), 0o644)
					}
					return nil
				}
			}
			result, err := f.publish(operations)
			var committed *FilePublicationCommittedError
			if err == nil || !errors.As(err, &committed) || committed.Output != f.output || committed.Digest != f.digest || !reflect.DeepEqual(result, FilePublication{}) {
				t.Fatalf("post-commit fault yielded result=%+v err=%v", result, err)
			}
			if fault != "removed output" {
				if _, statErr := os.Lstat(f.output); statErr != nil {
					t.Fatalf("publisher removed destination after failure: %v", statErr)
				}
			}
			if fault == "replacement other bytes" {
				got, readErr := os.ReadFile(f.output)
				if readErr != nil || string(got) != "replacement belongs to another writer" {
					t.Fatalf("publisher changed replacement output: %v", readErr)
				}
			}
			assertStagedPublicationSourceUnchanged(t, f)
			if fault != "cleanup" {
				assertNoStagedPublicationNames(t, filepath.Dir(f.output))
			}
		})
	}
}

func TestStagedPublicationRejectsStagingNameReplacementWithoutDeletingIt(t *testing.T) {
	f := newStagedPublicationFixture(t)
	var replaced string
	operations := systemStagedPublishOperations()
	operations.afterCopy = func() error {
		entries, err := os.ReadDir(filepath.Dir(f.output))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".pgworkbench-publish-") {
				replaced = filepath.Join(filepath.Dir(f.output), entry.Name())
				if err := os.Rename(replaced, replaced+"-retained"); err != nil {
					return err
				}
				return os.WriteFile(replaced, []byte("other writer staging"), 0o644)
			}
		}
		return fmt.Errorf("owned staging name missing")
	}
	result, err := f.publish(operations)
	var committed *FilePublicationCommittedError
	if err == nil || errors.As(err, &committed) || !reflect.DeepEqual(result, FilePublication{}) {
		t.Fatalf("replaced staging returned result=%+v err=%v", result, err)
	}
	got, readErr := os.ReadFile(replaced)
	if readErr != nil || string(got) != "other writer staging" {
		t.Fatalf("replacement staging was removed: %v", readErr)
	}
	if _, statErr := os.Lstat(f.output); !os.IsNotExist(statErr) {
		t.Fatalf("replacement staging was published: %v", statErr)
	}
}

func TestStagedPublicationEntryRechecksIdentityAndModesAfterHash(t *testing.T) {
	for _, mutation := range []string{"mode", "hardlink", "replacement", "content"} {
		t.Run(mutation, func(t *testing.T) {
			f := newStagedPublicationFixture(t)
			if _, err := f.publish(systemStagedPublishOperations()); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(f.output)
			if err != nil {
				t.Fatal(err)
			}
			parent, err := openStagedPublicationDirectory(filepath.Dir(f.output))
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			hook := func() error {
				switch mutation {
				case "mode":
					return os.Chmod(f.output, 0o600)
				case "hardlink":
					return os.Link(f.output, f.output+"-linked")
				case "replacement":
					if err := os.Rename(f.output, f.output+"-retained"); err != nil {
						return err
					}
					return os.WriteFile(f.output, f.content, 0o644)
				case "content":
					return os.WriteFile(f.output, bytes.Repeat([]byte{'x'}, len(f.content)), 0o644)
				}
				return nil
			}
			if err := confirmStagedPublicationEntryWithHook(parent, filepath.Base(f.output), info, f.digest, int64(len(f.content)), 1, hook); err == nil {
				t.Fatal("mutation after digest confirmation was not rejected")
			}
		})
	}
}

func assertStagedPublicationSourceUnchanged(t *testing.T, f stagedPublicationFixture) {
	t.Helper()
	entries, err := os.ReadDir(f.source)
	if err != nil || len(entries) != 1 || entries[0].Name() != "sentinel" {
		t.Fatalf("immutable source was changed: entries=%v err=%v", entries, err)
	}
	content, err := os.ReadFile(filepath.Join(f.source, "sentinel"))
	if err != nil || string(content) != "immutable" {
		t.Fatalf("immutable source content changed: %v", err)
	}
}

func assertNoStagedPublicationNames(t *testing.T, directory string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".pgworkbench-publish-") {
			t.Fatalf("owned temporary staging name leaked: %s", entry.Name())
		}
	}
}
