package benchmarkstudy

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

func TestStudyBundleDeterministicCompleteAndIncompleteRelocation(t *testing.T) {
	cli := buildStudyBundleCLI(t)
	for _, incomplete := range []bool{false, true} {
		t.Run(fmt.Sprint(incomplete), func(t *testing.T) {
			f := newRuntimeFixture(t)
			if incomplete {
				f.options.SeriesOptions.RunExperiment = runtimeFailedExperiment
			}
			r, runErr := f.run()
			if !incomplete && runErr != nil || incomplete && runErr == nil {
				t.Fatalf("study fixture: %v", runErr)
			}
			if r.ArtifactDir == "" || r.SchemaVersion != RunSchemaVersion {
				t.Fatalf("fixture has no finalized evidence: %+v", r)
			}
			before, err := artifactbundle.Scan(r.ArtifactDir, "")
			if err != nil {
				t.Fatal(err)
			}
			first, err := CreateBundle(f.root, r.ArtifactDir, "", time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			if first.Output != r.ArtifactDir+".tar.gz" || first.RootName != "pgworkbench-benchmark-study-"+r.RunID || first.PublicationStatus != "confirmed" {
				t.Fatalf("bundle defaults: %+v", first)
			}
			second, err := CreateBundle(f.root, r.RunID, filepath.Join(t.TempDir(), "again.tar.gz"), time.Unix(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			if first.Digest != second.Digest || first.TreeDigest != second.TreeDigest || first.Bytes != second.Bytes {
				t.Fatalf("non-deterministic transport: %+v %+v", first, second)
			}
			archiveDigest, err := evidence.DigestFile(first.Output)
			if err != nil || archiveDigest != first.Digest {
				t.Fatalf("archive checksum: %s %s %v", archiveDigest, first.Digest, err)
			}
			after, err := artifactbundle.Scan(r.ArtifactDir, "")
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatalf("bundling mutated study: %v", err)
			}
			if _, err := CreateBundle(f.root, r.RunID, first.Output, time.Time{}); err == nil {
				t.Fatal("archive overwritten")
			}
			dir := extractStudyBundle(t, first.Output, first.RootName)
			// Removing the original path makes accidental fallback to its source
			// obvious; only the relocated extracted tree remains available.
			if err := os.Rename(f.root, f.root+"-retained"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Rename(f.root+"-retained", f.root) })
			t.Setenv("PATH", "")
			v, err := VerifyBundle(dir)
			if err != nil || !v.IsValid() || v.Study == nil || v.Study.Result == nil || v.Study.Result.Status != r.Status || v.Study.Result.Decision != r.Decision {
				t.Fatalf("relocated closure: %v %+v", err, v)
			}
			validateStudyBundleSchema(t, *v.Inventory)
			archiveCheck := exec.Command(cli, "benchmark", "study-verify", "--json", "--archive", second.Output)
			archiveCheck.Dir = t.TempDir()
			output, err := archiveCheck.CombinedOutput()
			var summary struct {
				Valid    bool   `json:"valid"`
				RunID    string `json:"run_id"`
				Status   string `json:"status"`
				Decision string `json:"decision"`
			}
			if err != nil || json.Unmarshal(output, &summary) != nil || !summary.Valid ||
				summary.RunID != r.RunID || summary.Status != r.Status || summary.Decision != r.Decision {
				t.Fatalf("standalone study archive check: %v %s", err, output)
			}
			if !incomplete {
				assertStudyBundleCLIRoundTrip(t, cli, dir, first)
			}
		})
	}
}

func buildStudyBundleCLI(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "pgworkbench")
	command := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", binary, "./cmd/pgworkbench")
	command.Dir = root
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build study bundle CLI: %v\n%s", err, output)
	}
	return binary
}

func assertStudyBundleCLIRoundTrip(t *testing.T, binary, dir string, original BundleResult) {
	t.Helper()
	external := t.TempDir()
	run := func(args ...string) []byte {
		t.Helper()
		command := exec.Command(binary, args...)
		command.Dir = external
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("standalone CLI %v: %v\n%s", args, err, output)
		}
		return output
	}
	assertValid := func(root string) {
		t.Helper()
		var verified BundleVerification
		if err := json.Unmarshal(run("benchmark", "study-verify", "--bundle", "--json", root), &verified); err != nil || !verified.IsValid() {
			t.Fatalf("standalone CLI bundle verification: %v %+v", err, verified)
		}
	}
	assertValid(dir)
	var created BundleResult
	output := run("benchmark", "study-bundle", "--json", filepath.Join(dir, "runs", "benchmark-study", original.RunID), filepath.Join(external, "cli.tar.gz"))
	if err := json.Unmarshal(output, &created); err != nil || created.Digest != original.Digest || created.TreeDigest != original.TreeDigest {
		t.Fatalf("standalone CLI deterministic bundle: %v %+v", err, created)
	}
	assertValid(extractStudyBundle(t, created.Output, created.RootName))
}

func TestStudyBundleRejectsTamperedInventoryAndTransitiveEvidence(t *testing.T) {
	f := newRuntimeFixture(t)
	r, err := f.run()
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CreateBundle(f.root, r.RunID, filepath.Join(t.TempDir(), "study.tar.gz"), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	pristine := extractStudyBundle(t, bundle.Output, bundle.RootName)
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, string)
	}{
		{"missing inventory", func(t *testing.T, d string) {
			if err := os.Remove(filepath.Join(d, BundleInventoryName)); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing file", func(t *testing.T, d string) {
			if err := os.Remove(filepath.Join(d, "runs/benchmark-study/"+r.RunID, "summary.md")); err != nil {
				t.Fatal(err)
			}
		}},
		{"extra file", func(t *testing.T, d string) { writeRuntimeFile(t, filepath.Join(d, "extra"), "x") }},
		{"extra empty directory", func(t *testing.T, d string) {
			if err := os.Mkdir(filepath.Join(d, "extra"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"file mode", func(t *testing.T, d string) {
			if err := os.Chmod(filepath.Join(d, BundleInventoryName), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"directory mode", func(t *testing.T, d string) {
			if err := os.Chmod(filepath.Join(d, "runs"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"root mode", func(t *testing.T, d string) {
			if err := os.Chmod(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"hardlink", func(t *testing.T, d string) {
			if err := os.Link(filepath.Join(d, BundleInventoryName), filepath.Join(t.TempDir(), "linked")); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink", func(t *testing.T, d string) {
			if err := os.Symlink(filepath.Join(d, "runs"), filepath.Join(d, "extra")); err != nil {
				t.Fatal(err)
			}
		}},
		{"canonical JSON", func(t *testing.T, d string) { appendStudyBytes(t, filepath.Join(d, BundleInventoryName), " ") }},
		{"unknown field", func(t *testing.T, d string) {
			mutateRawStudyJSON(t, d, BundleInventoryName, func(v map[string]any) { v["extra"] = true })
		}},
		{"missing field", func(t *testing.T, d string) {
			mutateRawStudyJSON(t, d, BundleInventoryName, func(v map[string]any) { delete(v, "result_digest") })
		}},
		{"null field", func(t *testing.T, d string) {
			mutateRawStudyJSON(t, d, BundleInventoryName, func(v map[string]any) { v["files"] = nil })
		}},
		{"duplicate key", func(t *testing.T, d string) {
			p := filepath.Join(d, BundleInventoryName)
			b, e := os.ReadFile(p)
			if e != nil {
				t.Fatal(e)
			}
			b = []byte(strings.Replace(string(b), "{", "{\"run_id\":\"other\",", 1))
			if e := os.WriteFile(p, b, 0o644); e != nil {
				t.Fatal(e)
			}
		}},
		{"transplanted identity", func(t *testing.T, d string) {
			mutateBundleInventory(t, d, func(i *BundleInventory) { i.ResultDigest = "sha256:" + strings.Repeat("0", 64) })
		}},
		{"wrong count", func(t *testing.T, d string) { mutateBundleInventory(t, d, func(i *BundleInventory) { i.FileCount++ }) }},
		{"wrong bytes", func(t *testing.T, d string) {
			mutateBundleInventory(t, d, func(i *BundleInventory) { i.TotalSizeBytes++ })
		}},
		{"duplicate path", func(t *testing.T, d string) {
			mutateBundleInventory(t, d, func(i *BundleInventory) {
				i.Files = append(i.Files, i.Files[0])
				i.FileCount++
				i.TotalSizeBytes += i.Files[0].Size
			})
		}},
		{"escaping path", func(t *testing.T, d string) {
			mutateBundleInventory(t, d, func(i *BundleInventory) { i.StudyRef = "../outside" })
		}},
		{"redigested extra root", func(t *testing.T, d string) {
			writeRuntimeFile(t, filepath.Join(d, "extra"), "x")
			refreshStudyBundleInventory(t, d)
		}},
		{"redigested broken study", func(t *testing.T, d string) {
			study := filepath.Join(d, "runs/benchmark-study/"+r.RunID)
			mutateResult(t, study, func(result *Result) { result.Analysis.LogEstimate.MeanEffectPct++ })
			refreshStudyBundleInventory(t, d)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := filepath.Join(t.TempDir(), "bundle")
			if err := artifactbundle.CopyTree(pristine, d); err != nil {
				t.Fatal(err)
			}
			tc.mutate(t, d)
			v, err := VerifyBundle(d)
			if err == nil && v.IsValid() {
				t.Fatal("tampered bundle verified")
			}
		})
	}
}

func TestStudyBundleRejectsUnsafeOutputsAndStagingFaults(t *testing.T) {
	f := newRuntimeFixture(t)
	r, err := f.run()
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{r.ArtifactDir, filepath.Join(r.ArtifactDir, "nested", "bundle.tar.gz")} {
		if _, err := CreateBundle(f.root, r.RunID, output, time.Time{}); err == nil {
			t.Fatalf("source-overlapping output accepted: %s", output)
		}
	}
	link := filepath.Join(t.TempDir(), "linked-source")
	if err := os.Symlink(r.ArtifactDir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateBundle(f.root, r.RunID, filepath.Join(link, "bundle.tar.gz"), time.Time{}); err == nil {
		t.Fatal("symlink alias allowed output inside source")
	}
	for _, stagePhase := range []bool{true, false} {
		output := filepath.Join(t.TempDir(), "failure.tar.gz")
		fault := func(stage string) error { writeRuntimeFile(t, filepath.Join(stage, "unexpected"), "x"); return nil }
		var first, last func(string) error
		if stagePhase {
			first = fault
		} else {
			last = fault
		}
		if _, err := createStudyBundle(f.root, r.RunID, output, time.Time{}, first, last); err == nil {
			t.Fatal("mutated staging tree was archived")
		}
		if _, err := os.Lstat(output); !os.IsNotExist(err) {
			t.Fatalf("failed staging published archive: %v", err)
		}
	}
	parent := filepath.Join(t.TempDir(), "output-parent")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	rebind := func(string) error {
		if err := os.Rename(parent, parent+"-retained"); err != nil {
			return err
		}
		return os.Symlink(r.ArtifactDir, parent)
	}
	if _, err := createStudyBundle(f.root, r.RunID, filepath.Join(parent, "rebound.tar.gz"), time.Time{}, rebind, nil); err == nil {
		t.Fatal("output parent rebound into immutable study was accepted")
	}
	if _, err := os.Lstat(filepath.Join(r.ArtifactDir, "rebound.tar.gz")); !os.IsNotExist(err) {
		t.Fatalf("rebound output wrote into study: %v", err)
	}
	if _, err := CreateBundle(f.root, r.RunID, filepath.Join(t.TempDir(), "negative.tar.gz"), time.Unix(-1, 0)); err == nil {
		t.Fatal("negative epoch accepted")
	}
	partial := filepath.Join(t.TempDir(), "partial")
	if err := os.Mkdir(partial, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateBundle(f.root, partial, filepath.Join(t.TempDir(), "partial.tar.gz"), time.Time{}); err == nil {
		t.Fatal("unfinished reservation archived")
	}
	replacedParent := filepath.Join(t.TempDir(), "parent")
	if err := os.Mkdir(replacedParent, 0o755); err != nil {
		t.Fatal(err)
	}
	originalStudy := r.ArtifactDir + "-retained"
	replaceSource := func(string) error {
		if err := os.Rename(r.ArtifactDir, originalStudy); err != nil {
			return err
		}
		if err := os.Mkdir(r.ArtifactDir, 0o755); err != nil {
			return err
		}
		if err := os.Rename(replacedParent, replacedParent+"-retained"); err != nil {
			return err
		}
		return os.Symlink(originalStudy, replacedParent)
	}
	if _, err := createStudyBundle(f.root, r.RunID, filepath.Join(replacedParent, "rebound-original.tar.gz"), time.Time{}, replaceSource, nil); err == nil {
		t.Fatal("replaced source root identity was accepted")
	}
	if _, err := os.Lstat(filepath.Join(originalStudy, "rebound-original.tar.gz")); !os.IsNotExist(err) {
		t.Fatalf("archive was written into renamed original source: %v", err)
	}
}

func extractStudyBundle(t *testing.T, archive, rootName string) string {
	t.Helper()
	destination := t.TempDir()
	file, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer compressed.Close()
	if !compressed.ModTime.IsZero() || compressed.Name != "" || compressed.Comment != "" || compressed.OS != 255 {
		t.Fatalf("unexpected gzip metadata: %+v", compressed.Header)
	}
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(header.Name, "/")
		if !evidence.IsPortablePath(name) || name != rootName && !strings.HasPrefix(name, rootName+"/") {
			t.Fatalf("unsafe archive path %q", name)
		}
		if header.Uid != 0 || header.Gid != 0 || header.Uname != "root" || header.Gname != "root" || header.ModTime.Unix() != 0 {
			t.Fatalf("noncanonical archive metadata: %+v", header)
		}
		target := filepath.Join(destination, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if header.Mode != 0o755 {
				t.Fatal("directory mode")
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, 0o755); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			if header.Mode != 0o644 {
				t.Fatal("file mode")
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			_, copyErr := io.Copy(out, reader)
			modeErr := out.Chmod(0o644)
			closeErr := out.Close()
			if copyErr != nil || modeErr != nil || closeErr != nil {
				t.Fatalf("extract: %v %v %v", copyErr, modeErr, closeErr)
			}
		default:
			t.Fatalf("unsafe archive type: %d", header.Typeflag)
		}
	}
	return filepath.Join(destination, rootName)
}

func mutateBundleInventory(t *testing.T, dir string, mutate func(*BundleInventory)) {
	t.Helper()
	var inventory BundleInventory
	readRuntimeJSON(t, filepath.Join(dir, BundleInventoryName), &inventory)
	mutate(&inventory)
	overwriteStudyJSON(t, filepath.Join(dir, BundleInventoryName), inventory)
}
func refreshStudyBundleInventory(t *testing.T, dir string) {
	t.Helper()
	mutateBundleInventory(t, dir, func(i *BundleInventory) {
		snapshot, err := artifactbundle.Scan(dir, BundleInventoryName)
		if err != nil {
			t.Fatal(err)
		}
		i.Files, i.Directories = snapshot.Files, snapshot.Directories
		i.FileCount, i.DirectoryCount = len(snapshot.Files), len(snapshot.Directories)
		i.TotalSizeBytes, err = studyBundleBytes(snapshot.Files)
		if err != nil {
			t.Fatal(err)
		}
		i.TreeDigest, err = artifactbundle.TreeDigest(snapshot)
		if err != nil {
			t.Fatal(err)
		}
	})
}
func validateStudyBundleSchema(t *testing.T, inventory BundleInventory) {
	t.Helper()
	set, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.ValidateJSON("benchmark-study-bundle.schema.json", content); err != nil {
		t.Fatal(err)
	}
}
