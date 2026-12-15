package artifactbundle

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
)

func TestCopyTreeNormalizesAndScanReturnsClosedPortableSnapshot(t *testing.T) {
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(source, "z", "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(source, "z"), 0o711); err != nil {
		t.Fatal(err)
	}
	writeArtifactFile(t, filepath.Join(source, "a.txt"), "alpha\n", 0o600)
	writeArtifactFile(t, filepath.Join(source, "z", "deep", "b.txt"), "beta\n", 0o755)
	writeArtifactFile(t, filepath.Join(source, "inventory.json"), "excluded\n", 0o600)
	writeArtifactFile(t, filepath.Join(source, "z", "inventory.json"), "included\n", 0o640)

	destination := filepath.Join(t.TempDir(), "new", "bundle")
	if err := CopyTree(source, destination); err != nil {
		t.Fatal(err)
	}

	for _, directory := range []string{
		destination,
		filepath.Join(destination, "empty"),
		filepath.Join(destination, "z"),
		filepath.Join(destination, "z", "deep"),
	} {
		info, err := os.Lstat(directory)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != os.ModeDir|DirectoryMode {
			t.Fatalf("directory %s mode = %v, want drwxr-xr-x", directory, info.Mode())
		}
	}
	for _, name := range []string{"a.txt", "inventory.json", "z/deep/b.txt", "z/inventory.json"} {
		info, err := os.Lstat(filepath.Join(destination, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != os.FileMode(FileMode) {
			t.Fatalf("file %s mode = %v, want -rw-r--r--", name, info.Mode())
		}
	}

	snapshot, err := Scan(destination, "inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	want := Snapshot{
		Files: []File{
			{Path: "a.txt", Size: 6, Digest: evidence.DigestBytes([]byte("alpha\n")), Mode: FileMode},
			{Path: "z/deep/b.txt", Size: 5, Digest: evidence.DigestBytes([]byte("beta\n")), Mode: FileMode},
			{Path: "z/inventory.json", Size: 9, Digest: evidence.DigestBytes([]byte("included\n")), Mode: FileMode},
		},
		Directories: []Directory{
			{Path: "empty", Mode: uint32(DirectoryMode)},
			{Path: "z", Mode: uint32(DirectoryMode)},
			{Path: "z/deep", Mode: uint32(DirectoryMode)},
		},
	}
	if !reflect.DeepEqual(snapshot, want) {
		t.Fatalf("Scan() = %#v, want %#v", snapshot, want)
	}
	if issues := Compare(want, snapshot); len(issues) != 0 {
		t.Fatalf("Compare() failed to retain the preserved empty directory: %v", issues)
	}

	content, err := os.ReadFile(filepath.Join(destination, "z", "deep", "b.txt"))
	if err != nil || string(content) != "beta\n" {
		t.Fatalf("copied content = %q, err = %v", content, err)
	}
}

func TestCopyTreeRejectsUnsafeSourcesAndCleansItsDestination(t *testing.T) {
	t.Run("destination within source", func(t *testing.T) {
		source := t.TempDir()
		writeArtifactFile(t, filepath.Join(source, "safe.txt"), "safe\n", 0o644)
		destination := filepath.Join(source, "missing", "bundle")
		if err := CopyTree(source, destination); !errors.Is(err, pathguard.ErrOutputWithinSource) {
			t.Fatalf("CopyTree() error = %v, want containment rejection", err)
		}
		if _, err := os.Lstat(filepath.Join(source, "missing")); !os.IsNotExist(err) {
			t.Fatalf("unsafe destination parent was created: %v", err)
		}
	})

	t.Run("existing destination", func(t *testing.T) {
		source := t.TempDir()
		writeArtifactFile(t, filepath.Join(source, "safe.txt"), "safe\n", 0o644)
		destination := filepath.Join(t.TempDir(), "existing")
		if err := os.Mkdir(destination, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := CopyTree(source, destination); !errors.Is(err, pathguard.ErrOutputExists) {
			t.Fatalf("CopyTree() error = %v, want existing destination rejection", err)
		}
	})

	t.Run("source root symlink", func(t *testing.T) {
		source := t.TempDir()
		alias := filepath.Join(t.TempDir(), "source-link")
		if err := os.Symlink(source, alias); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if err := CopyTree(alias, filepath.Join(t.TempDir(), "bundle")); err == nil || !strings.Contains(err.Error(), "real directory") {
			t.Fatalf("CopyTree() error = %v, want source symlink rejection", err)
		}
	})

	t.Run("nested symlink", func(t *testing.T) {
		source := t.TempDir()
		writeArtifactFile(t, filepath.Join(source, "a-safe.txt"), "safe\n", 0o644)
		if err := os.Symlink("a-safe.txt", filepath.Join(source, "z-link.txt")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		outside := t.TempDir()
		destination := filepath.Join(outside, "new", "bundle")
		if err := CopyTree(source, destination); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("CopyTree() error = %v, want nested symlink rejection", err)
		}
		if _, err := os.Lstat(destination); !os.IsNotExist(err) {
			t.Fatalf("failed copy left destination behind: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
			t.Fatalf("failed copy left its new parent behind: %v", err)
		}
	})

	t.Run("non portable path", func(t *testing.T) {
		source := t.TempDir()
		writeArtifactFile(t, filepath.Join(source, "bad:name"), "bad\n", 0o644)
		if err := CopyTree(source, filepath.Join(t.TempDir(), "bundle")); err == nil || !strings.Contains(err.Error(), "not portable") {
			t.Fatalf("CopyTree() error = %v, want portable path rejection", err)
		}
	})

	t.Run("special mode bits", func(t *testing.T) {
		source := t.TempDir()
		filePath := filepath.Join(source, "special.txt")
		writeArtifactFile(t, filePath, "special\n", 0o644)
		if !enableSpecialMode(t, filePath) {
			t.Skip("filesystem does not preserve special mode bits")
		}
		if err := CopyTree(source, filepath.Join(t.TempDir(), "bundle")); err == nil || !strings.Contains(err.Error(), "special mode bits") {
			t.Fatalf("CopyTree() error = %v, want special mode rejection", err)
		}
	})
}

func TestScanRejectsUnsafeEntriesAndInvalidExclusion(t *testing.T) {
	for _, excluded := range []string{"nested/inventory.json", "../inventory.json", "/inventory.json", `bad\name`} {
		t.Run("excluded "+strings.ReplaceAll(excluded, "/", "_"), func(t *testing.T) {
			if _, err := Scan(t.TempDir(), excluded); err == nil || !strings.Contains(err.Error(), "portable root filename") {
				t.Fatalf("Scan() error = %v, want excluded-name rejection", err)
			}
		})
	}

	tests := []struct {
		name      string
		mutate    func(*testing.T, string)
		wantIssue string
	}{
		{
			name: "file mode drift",
			mutate: func(t *testing.T, root string) {
				if err := os.Chmod(filepath.Join(root, "artifact.txt"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantIssue: "file mode is not 0644",
		},
		{
			name: "directory mode drift",
			mutate: func(t *testing.T, root string) {
				if err := os.Chmod(filepath.Join(root, "nested"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantIssue: "directory mode is not 0755",
		},
		{
			name: "symlink",
			mutate: func(t *testing.T, root string) {
				if err := os.Symlink("artifact.txt", filepath.Join(root, "link.txt")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
			wantIssue: "contains symlink",
		},
		{
			name: "excluded inventory is still validated",
			mutate: func(t *testing.T, root string) {
				if err := os.Chmod(filepath.Join(root, "inventory.json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantIssue: "file mode is not 0644",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := normalizedTree(t)
			test.mutate(t, root)
			if _, err := Scan(root, "inventory.json"); err == nil || !strings.Contains(err.Error(), test.wantIssue) {
				t.Fatalf("Scan() error = %v, want issue containing %q", err, test.wantIssue)
			}
		})
	}

	t.Run("special mode bits", func(t *testing.T) {
		root := normalizedTree(t)
		filePath := filepath.Join(root, "artifact.txt")
		if !enableSpecialMode(t, filePath) {
			t.Skip("filesystem does not preserve special mode bits")
		}
		if _, err := Scan(root, "inventory.json"); err == nil || !strings.Contains(err.Error(), "special mode bits") {
			t.Fatalf("Scan() error = %v, want special mode rejection", err)
		}
	})
}

func TestBundleBoundsAreAppliedBeforeInventoryAllocation(t *testing.T) {
	oversized := Snapshot{Files: make([]File, MaxFiles+1), Directories: []Directory{}}
	if _, err := TreeDigest(oversized); err == nil || !strings.Contains(err.Error(), "file limit exceeded") {
		t.Fatalf("TreeDigest() error = %v, want bounded inventory rejection", err)
	}
	if issues := Compare(oversized, Snapshot{}); !containsIssue(issues, "file limit exceeded") {
		t.Fatalf("Compare() issues = %v, want bounded inventory rejection", issues)
	}
}

func TestPortablePathLengthUsesJSONSchemaCodePoints(t *testing.T) {
	digest := evidence.DigestBytes([]byte("x"))
	accepted := strings.Repeat("я", MaxPathLength)
	if _, err := TreeDigest(Snapshot{Files: []File{{Path: accepted, Size: 1, Digest: digest, Mode: FileMode}}, Directories: []Directory{}}); err != nil {
		t.Fatalf("TreeDigest() rejected %d-code-point portable path: %v", MaxPathLength, err)
	}
	rejected := accepted + "я"
	if _, err := TreeDigest(Snapshot{Files: []File{{Path: rejected, Size: 1, Digest: digest, Mode: FileMode}}, Directories: []Directory{}}); err == nil || !strings.Contains(err.Error(), "path limit exceeded") {
		t.Fatalf("TreeDigest() error = %v, want code-point path bound", err)
	}
}

func TestExcludedInventoryDoesNotConsumeSnapshotBudgets(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, DirectoryMode); err != nil {
		t.Fatal(err)
	}
	writeArtifactFile(t, filepath.Join(root, "inventory.json"), "{}\n", os.FileMode(FileMode))
	snapshot, err := Scan(root, "inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Files) != 0 || len(snapshot.Directories) != 0 {
		t.Fatalf("excluded inventory leaked into snapshot budgets: %#v", snapshot)
	}
}

func TestTreeDigestIsCanonicalAndRejectsInvalidFileSets(t *testing.T) {
	files := []File{
		{Path: "z.txt", Size: 1, Digest: evidence.DigestBytes([]byte("z")), Mode: FileMode},
		{Path: "a.txt", Size: 1, Digest: evidence.DigestBytes([]byte("a")), Mode: FileMode},
	}
	directories := []Directory{{Path: "nested", Mode: uint32(DirectoryMode)}}
	first, err := TreeDigest(Snapshot{Files: files, Directories: directories})
	if err != nil {
		t.Fatal(err)
	}
	reversed := []File{files[1], files[0]}
	second, err := TreeDigest(Snapshot{Files: reversed, Directories: directories})
	if err != nil {
		t.Fatal(err)
	}
	if first != second || !evidence.IsDigest(first) {
		t.Fatalf("canonical digests differ or are invalid: %q != %q", first, second)
	}
	if !reflect.DeepEqual(files, []File{
		{Path: "z.txt", Size: 1, Digest: evidence.DigestBytes([]byte("z")), Mode: FileMode},
		{Path: "a.txt", Size: 1, Digest: evidence.DigestBytes([]byte("a")), Mode: FileMode},
	}) {
		t.Fatalf("TreeDigest mutated caller input: %#v", files)
	}
	nilDigest, err := TreeDigest(Snapshot{})
	if err != nil {
		t.Fatal(err)
	}
	emptyDigest, err := TreeDigest(Snapshot{Files: []File{}, Directories: []Directory{}})
	if err != nil {
		t.Fatal(err)
	}
	if nilDigest != emptyDigest {
		t.Fatalf("nil and empty file sets differ: %q != %q", nilDigest, emptyDigest)
	}
	mutated := append([]File(nil), files...)
	mutated[0].Size++
	changed, err := TreeDigest(Snapshot{Files: mutated, Directories: directories})
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Fatal("tree digest did not bind file metadata")
	}

	valid := File{Path: "a.txt", Size: 1, Digest: evidence.DigestBytes([]byte("a")), Mode: FileMode}
	for _, test := range []struct {
		name  string
		files []File
	}{
		{name: "duplicate", files: []File{valid, valid}},
		{name: "traversal", files: []File{{Path: "../a.txt", Size: 1, Digest: valid.Digest, Mode: FileMode}}},
		{name: "negative size", files: []File{{Path: "a.txt", Size: -1, Digest: valid.Digest, Mode: FileMode}}},
		{name: "digest", files: []File{{Path: "a.txt", Size: 1, Digest: "sha256:bad", Mode: FileMode}}},
		{name: "mode", files: []File{{Path: "a.txt", Size: 1, Digest: valid.Digest, Mode: 0o600}}},
		{name: "file directory collision", files: []File{valid, {Path: "a.txt/nested", Size: 1, Digest: valid.Digest, Mode: FileMode}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := TreeDigest(Snapshot{Files: test.files}); err == nil {
				t.Fatalf("TreeDigest(%#v) unexpectedly succeeded", test.files)
			}
		})
	}
	directoryChanged, err := TreeDigest(Snapshot{
		Files:       files,
		Directories: []Directory{{Path: "other", Mode: uint32(DirectoryMode)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if directoryChanged == first {
		t.Fatal("tree digest did not bind directory metadata")
	}
}

func TestCompareDetectsClosedSetAndMetadataDrift(t *testing.T) {
	a := File{Path: "a.txt", Size: 1, Digest: evidence.DigestBytes([]byte("a")), Mode: FileMode}
	b := File{Path: "nested/b.txt", Size: 1, Digest: evidence.DigestBytes([]byte("b")), Mode: FileMode}
	baseline := Snapshot{Files: []File{a, b}, Directories: []Directory{{Path: "nested", Mode: uint32(DirectoryMode)}}}
	actual := Snapshot{Files: append([]File(nil), baseline.Files...), Directories: append([]Directory(nil), baseline.Directories...)}
	if issues := Compare(baseline, actual); len(issues) != 0 {
		t.Fatalf("matching tree issues = %v", issues)
	}

	tests := []struct {
		name     string
		recorded Snapshot
		actual   Snapshot
		want     []string
	}{
		{
			name:     "recorded unsorted",
			recorded: Snapshot{Files: []File{b, a}, Directories: baseline.Directories},
			actual:   actual,
			want:     []string{"inventory is not sorted"},
		},
		{
			name:     "recorded duplicate",
			recorded: Snapshot{Files: []File{a, a, b}, Directories: baseline.Directories},
			actual:   actual,
			want:     []string{"duplicate path", "file count mismatch"},
		},
		{
			name:     "recorded invalid path",
			recorded: Snapshot{Files: []File{{Path: "../a.txt", Size: a.Size, Digest: a.Digest, Mode: a.Mode}, b}, Directories: baseline.Directories},
			actual:   actual,
			want:     []string{"invalid file", "missing file: a.txt", "references missing file: ../a.txt"},
		},
		{
			name:     "actual unsorted",
			recorded: baseline,
			actual:   Snapshot{Files: []File{b, a}, Directories: baseline.Directories},
			want:     []string{"actual artifact bundle inventory is not sorted"},
		},
		{
			name:     "actual duplicate",
			recorded: baseline,
			actual:   Snapshot{Files: []File{a, a, b}, Directories: baseline.Directories},
			want:     []string{"actual artifact bundle inventory contains duplicate path", "file count mismatch"},
		},
		{
			name:     "path drift",
			recorded: baseline,
			actual: Snapshot{Files: []File{
				{Path: "other.txt", Size: a.Size, Digest: a.Digest, Mode: a.Mode}, b,
			}, Directories: baseline.Directories},
			want: []string{"missing file: other.txt", "references missing file: a.txt"},
		},
		{
			name:     "missing file",
			recorded: baseline,
			actual:   Snapshot{Files: []File{a}, Directories: []Directory{}},
			want:     []string{"file count mismatch", "references missing file: nested/b.txt", "references missing directory: nested"},
		},
		{
			name:     "extra file",
			recorded: baseline,
			actual: Snapshot{Files: []File{
				a, b, {Path: "z.txt", Size: 1, Digest: evidence.DigestBytes([]byte("z")), Mode: FileMode},
			}, Directories: baseline.Directories},
			want: []string{"file count mismatch", "missing file: z.txt"},
		},
		{
			name:     "mode drift",
			recorded: baseline,
			actual: Snapshot{Files: []File{
				{Path: a.Path, Size: a.Size, Digest: a.Digest, Mode: 0o600}, b,
			}, Directories: baseline.Directories},
			want: []string{"actual artifact bundle inventory contains invalid file", "file mode mismatch"},
		},
		{
			name:     "size drift",
			recorded: baseline,
			actual: Snapshot{Files: []File{
				{Path: a.Path, Size: a.Size + 1, Digest: a.Digest, Mode: a.Mode}, b,
			}, Directories: baseline.Directories},
			want: []string{"file size mismatch"},
		},
		{
			name:     "digest drift",
			recorded: baseline,
			actual: Snapshot{Files: []File{
				{Path: a.Path, Size: a.Size, Digest: evidence.DigestBytes([]byte("changed")), Mode: a.Mode}, b,
			}, Directories: baseline.Directories},
			want: []string{"file digest mismatch"},
		},
		{
			name:     "extra empty directory",
			recorded: baseline,
			actual: Snapshot{Files: append([]File(nil), baseline.Files...), Directories: []Directory{
				{Path: "empty", Mode: uint32(DirectoryMode)}, {Path: "nested", Mode: uint32(DirectoryMode)},
			}},
			want: []string{"directory count mismatch", "missing directory: empty"},
		},
		{
			name:     "directory set unsorted and duplicate",
			recorded: baseline,
			actual: Snapshot{Files: append([]File(nil), baseline.Files...), Directories: []Directory{
				{Path: "nested", Mode: uint32(DirectoryMode)}, {Path: "empty", Mode: uint32(DirectoryMode)}, {Path: "nested", Mode: uint32(DirectoryMode)},
			}},
			want: []string{"directory inventory is not sorted", "duplicate directory: nested", "missing directory: empty"},
		},
		{
			name:     "file directory collision",
			recorded: baseline,
			actual: Snapshot{Files: append([]File(nil), baseline.Files...), Directories: []Directory{
				{Path: "a.txt", Mode: uint32(DirectoryMode)}, {Path: "nested", Mode: uint32(DirectoryMode)},
			}},
			want: []string{"file/directory collision: a.txt", "missing directory: a.txt"},
		},
		{
			name:     "directory mode drift",
			recorded: baseline,
			actual: Snapshot{Files: append([]File(nil), baseline.Files...), Directories: []Directory{
				{Path: "nested", Mode: 0o700},
			}},
			want: []string{"actual artifact bundle inventory contains invalid directory", "directory mode mismatch"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			issues := Compare(test.recorded, test.actual)
			if !sort.StringsAreSorted(issues) {
				t.Fatalf("issues are not sorted: %v", issues)
			}
			for _, want := range test.want {
				if !containsIssue(issues, want) {
					t.Fatalf("issues %v do not contain %q", issues, want)
				}
			}
		})
	}
}

func normalizedTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeArtifactFile(t, filepath.Join(root, "artifact.txt"), "artifact\n", 0o644)
	writeArtifactFile(t, filepath.Join(root, "nested", "child.txt"), "child\n", 0o644)
	writeArtifactFile(t, filepath.Join(root, "inventory.json"), "inventory\n", 0o644)
	return root
}

func writeArtifactFile(t *testing.T, filePath, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filePath, mode); err != nil {
		t.Fatal(err)
	}
}

func enableSpecialMode(t *testing.T, filePath string) bool {
	t.Helper()
	if err := os.Chmod(filePath, os.FileMode(FileMode)|os.ModeSetuid); err != nil {
		return false
	}
	info, err := os.Lstat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()&os.ModeSetuid != 0
}

func containsIssue(issues []string, want string) bool {
	for _, issue := range issues {
		if strings.Contains(issue, want) {
			return true
		}
	}
	return false
}
