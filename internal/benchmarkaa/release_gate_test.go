package benchmarkaa

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	metricstest "github.com/r314tive/postgres-experiment-workbench/internal/benchmarkmetrics/testfixture"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/runstate"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestAAInitialArtifactWriteFailureLeavesNoPublishedDirectory(t *testing.T) {
	root := t.TempDir()
	writeAACatalog(t, root)
	options := syntheticAAOptions(t)
	options.Runtime = "docker"
	options.RunID = "aa-initial-write-failure"
	options.SeriesOptions.Runtime = "docker"
	options.SeriesOptions.NativeBindir = ""
	options.InspectHost = func(input benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
		artifact, err := syntheticAAQualification(input)
		if err != nil {
			return benchmarkqualify.Artifact{}, err
		}
		notANumber := math.NaN()
		artifact.Snapshot.Memory.AvailablePct.Value = &notANumber
		return artifact, nil
	}

	result, err := Run(root, speccatalog.New(root), "aa/calibration", options)
	if err == nil || !strings.Contains(err.Error(), "write before A/A host qualification") {
		t.Fatalf("initial artifact failure was not returned: result=%#v err=%v", result, err)
	}
	if result.ArtifactDir != "" {
		t.Fatalf("unpublished A/A run reported a final artifact directory: %#v", result)
	}
	finalDir := filepath.Join(root, "runs", "benchmark-aa", options.RunID)
	if _, statErr := os.Lstat(finalDir); !os.IsNotExist(statErr) {
		t.Fatalf("partial final A/A directory survived initialization failure: %v", statErr)
	}
	staging, globErr := filepath.Glob(filepath.Join(filepath.Dir(finalDir), "."+options.RunID+".staging-*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(staging) != 0 {
		t.Fatalf("A/A staging debris survived initialization failure: %v", staging)
	}
}

func TestAAFailedMidScheduleRetainsVerifiableDiagnosticOnlyArtifact(t *testing.T) {
	root := t.TempDir()
	writeAACatalog(t, root)
	options := syntheticAAOptions(t)
	options.RunID = "synthetic-aa-mid-schedule-failure"
	calls := 0
	options.SeriesOptions.RunExperiment = func(root string, catalog speccatalog.Catalog, input string, runOptions experimentrun.Options) (experimentrun.Result, error) {
		calls++
		if calls == 5 {
			return syntheticAAFailedExperiment(root, catalog, input, runOptions)
		}
		return syntheticAAExperiment(root, catalog, input, runOptions)
	}

	result, err := Run(root, speccatalog.New(root), "aa/calibration", options)
	if err == nil {
		t.Fatal("mid-schedule failure unexpectedly returned success")
	}
	if result.ArtifactDir == "" || result.Status == "completed" || result.Conclusion != DiagnosticConclusion {
		t.Fatalf("failed run did not retain a diagnostic-only terminal artifact: result=%#v err=%v", result, err)
	}
	verification, verifyErr := Verify(root, result.ArtifactDir)
	if verifyErr != nil {
		t.Fatal(verifyErr)
	}
	if !verification.IsValid() || verification.Result == nil || verification.Result.Status == "completed" || verification.Result.Conclusion != DiagnosticConclusion {
		t.Fatalf("failed A/A artifact is not structurally verifiable: %#v", verification)
	}
	armA := loadAASeriesForTamper(t, root, result.ArtifactDir, true)
	armB := loadAASeriesForTamper(t, root, result.ArtifactDir, false)
	if len(armA.Trials)+len(armB.Trials) != calls || len(armA.Trials)+len(armB.Trials) >= 20 {
		t.Fatalf("failed schedule population was not retained exactly: calls=%d armA=%d armB=%d", calls, len(armA.Trials), len(armB.Trials))
	}
	failed := 0
	for _, series := range []benchmarkrun.Series{armA, armB} {
		for _, trial := range series.Trials {
			if trial.Status == "failed" {
				failed++
			}
		}
	}
	if failed != 1 {
		t.Fatalf("failed schedule retained %d failed trials, want one", failed)
	}
	content := string(readAAFile(t, filepath.Join(result.ArtifactDir, "result.json")))
	for _, forbidden := range []string{`"decision"`, `"verdict"`, `"regression_threshold"`} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("diagnostic-only failed artifact contains causal field %s", forbidden)
		}
	}
}

func TestAAReleaseArtifactIsZeroEffectDeterministicAndRelocatable(t *testing.T) {
	fixture := produceAAFixture(t)
	assertZeroAADiagnostics(t, fixture.result)

	epoch := time.Unix(1_700_000_000, 0).UTC()
	firstArchive := filepath.Join(t.TempDir(), "aa-calibration.tar.gz")
	first, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, firstArchive, epoch)
	if err != nil {
		t.Fatal(err)
	}
	secondArchive := filepath.Join(t.TempDir(), "aa-calibration.tar.gz")
	second, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, secondArchive, epoch)
	if err != nil {
		t.Fatal(err)
	}
	if first.Series != 2 || first.LinkedRuns != 20 || first.Files == 0 || !evidence.IsDigest(first.Digest) || !evidence.IsDigest(first.TreeDigest) {
		t.Fatalf("unexpected A/A bundle closure: %#v", first)
	}
	if first.Digest != second.Digest || string(readAAFile(t, firstArchive)) != string(readAAFile(t, secondArchive)) {
		t.Fatal("identical A/A inputs did not produce byte-for-byte deterministic bundles")
	}

	hiddenSource := fixture.root + "-moved"
	if err := os.Rename(fixture.root, hiddenSource); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Rename(hiddenSource, fixture.root); err != nil {
			t.Errorf("restore source fixture: %v", err)
		}
	}()
	extractRoot := t.TempDir()
	extractAABundle(t, firstArchive, extractRoot)
	bundleRoot := filepath.Join(extractRoot, first.RootName)
	relocatedRun := filepath.Join(bundleRoot, "runs", "benchmark-aa", fixture.result.RunID)
	verification, err := VerifyBundle(bundleRoot, relocatedRun)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() {
		t.Fatalf("relocated A/A bundle is invalid: %v", verification.Issues)
	}
	if verification.Result == nil || verification.Result.RunDir != "." || filepath.IsAbs(verification.Result.ArmA.Ref) || filepath.IsAbs(verification.Result.ArmB.Ref) {
		t.Fatalf("relocated A/A result is not portable: %#v", verification.Result)
	}
	assertZeroAADiagnostics(t, *verification.Result)
}

func TestAABundleRetainsInventoriedEmptyLinkedRunDirectory(t *testing.T) {
	fixture := produceAAFixture(t)
	series := loadAASeriesForTamper(t, fixture.root, fixture.result.ArtifactDir, true)
	hooksRef := filepath.ToSlash(filepath.Join(series.Trials[0].RunRef, "hooks"))
	hooksPath := filepath.Join(fixture.root, filepath.FromSlash(hooksRef))
	entries, err := os.ReadDir(hooksPath)
	if err != nil || len(entries) != 0 {
		t.Fatalf("fixture did not bind an empty linked-run directory before result finalization: entries=%v err=%v", entries, err)
	}

	archivePath := filepath.Join(t.TempDir(), "empty-directory.tar.gz")
	bundle, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, archivePath, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	extractRoot := t.TempDir()
	extractAABundle(t, archivePath, extractRoot)
	bundleRoot := filepath.Join(extractRoot, bundle.RootName)
	inventory := readAABundleInventory(t, bundleRoot)
	found := false
	for _, directory := range inventory.Directories {
		if directory.Path == hooksRef && directory.Mode == uint32(artifactbundle.DirectoryMode) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("empty linked-run directory %q is absent from inventory", hooksRef)
	}
	if info, err := os.Lstat(filepath.Join(bundleRoot, filepath.FromSlash(hooksRef))); err != nil || info.Mode() != os.ModeDir|0o755 {
		t.Fatalf("empty linked-run directory was not retained with mode 0755: info=%v err=%v", info, err)
	}
	relocatedRun := filepath.Join(bundleRoot, "runs", "benchmark-aa", fixture.result.RunID)
	verification, err := VerifyBundle(bundleRoot, relocatedRun)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() {
		t.Fatalf("bundle with inventoried empty linked-run directory is invalid: %v", verification.Issues)
	}
}

func TestCreateAABundleRejectsTamperedStageBeforePublication(t *testing.T) {
	fixture := produceAAFixture(t)
	output := filepath.Join(t.TempDir(), "tampered-stage.tar.gz")
	_, err := createBundle(fixture.root, fixture.result.ArtifactDir, output, time.Unix(0, 0).UTC(), func(stage string) error {
		stageInfo, statErr := os.Lstat(stage)
		if statErr != nil || stageInfo.Mode() != os.ModeDir|0o755 {
			t.Fatalf("bundle content staging root is not a real 0755 directory: info=%v err=%v", stageInfo, statErr)
		}
		outerInfo, statErr := os.Lstat(filepath.Dir(stage))
		if statErr != nil || outerInfo.Mode() != os.ModeDir|0o700 {
			t.Fatalf("bundle outer staging directory is not a real 0700 directory: info=%v err=%v", outerInfo, statErr)
		}
		path := filepath.Join(stage, "runs", "benchmark-aa", fixture.result.RunID, "result.json")
		return os.WriteFile(path, append(readAAFile(t, path), ' '), 0o644)
	})
	if err == nil || !strings.Contains(err.Error(), "staged A/A bundle is invalid") {
		t.Fatalf("tampered staged A/A bundle was not rejected: %v", err)
	}
	if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
		t.Fatalf("archive exists after staged verification failure: %v", statErr)
	}
}

func TestCreateAABundleRejectsEntryAddedAfterArchiveInventory(t *testing.T) {
	fixture := produceAAFixture(t)
	output := filepath.Join(t.TempDir(), "late-entry.tar.gz")
	_, err := createBundleWithArchiveValidationHook(
		fixture.root,
		fixture.result.ArtifactDir,
		output,
		time.Unix(0, 0).UTC(),
		nil,
		func(sourceRoot string) error {
			return os.WriteFile(filepath.Join(sourceRoot, "late-entry.txt"), []byte("must not be archived\n"), 0o644)
		},
	)
	if err == nil || !strings.Contains(err.Error(), "terminal A/A archive source is invalid") {
		t.Fatalf("entry added after archive inventory was not rejected: %v", err)
	}
	if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
		t.Fatalf("archive exists after terminal source validation failure: %v", statErr)
	}
}

func TestAALiveArtifactRejectsUnexpectedEntriesBeforeBundling(t *testing.T) {
	fixture := produceAAFixture(t)
	tests := []struct {
		name      string
		path      string
		prepare   func(*testing.T, string)
		cleanup   func(*testing.T, string)
		wantIssue string
	}{
		{
			name: "extra root file", path: filepath.Join(fixture.result.ArtifactDir, "unexpected.txt"),
			prepare: func(t *testing.T, path string) { writeAAFile(t, path, "unexpected\n") },
			cleanup: func(t *testing.T, path string) {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			},
			wantIssue: "A/A artifact root contains unexpected entry",
		},
		{
			name: "nested qualification directory", path: filepath.Join(fixture.result.ArtifactDir, "qualification", "unexpected"),
			prepare: func(t *testing.T, path string) {
				writeAAFile(t, filepath.Join(path, "note.txt"), "unexpected\n")
			},
			cleanup: func(t *testing.T, path string) {
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			},
			wantIssue: "A/A qualification contains unexpected entry",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.prepare(t, test.path)
			defer test.cleanup(t, test.path)

			verification, err := Verify(fixture.root, fixture.result.ArtifactDir)
			if err != nil {
				t.Fatal(err)
			}
			if verification.IsValid() || !aaReasonContains(verification.Issues, test.wantIssue) {
				t.Fatalf("unexpected live entry was not rejected with %q: %v", test.wantIssue, verification.Issues)
			}

			output := filepath.Join(t.TempDir(), "must-not-exist.tar.gz")
			if _, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, output, time.Unix(0, 0).UTC()); err == nil || !strings.Contains(err.Error(), "A/A benchmark artifact is invalid") {
				t.Fatalf("bundle creation accepted an unexpected live entry: %v", err)
			}
			if _, err := os.Lstat(output); !os.IsNotExist(err) {
				t.Fatalf("bundle output exists after live closure rejection: %v", err)
			}
		})
	}
}

func TestAALiveVerifierReopensEffectiveSettingsRawSource(t *testing.T) {
	fixture := produceAAFixture(t)
	seriesPath := filepath.Join(fixture.root, filepath.FromSlash(fixture.result.ArmA.Ref), "result.json")
	var series benchmarkrun.Series
	readAAJSON(t, seriesPath, &series)
	if len(series.Trials) == 0 || series.Trials[0].EffectiveSettings == nil {
		t.Fatal("synthetic A/A fixture has no effective pg_settings evidence")
	}
	rawPath := filepath.Join(fixture.root, filepath.FromSlash(series.Trials[0].RunRef), filepath.FromSlash(series.Trials[0].EffectiveSettings.Source.Path))
	if err := os.WriteFile(rawPath, append(readAAFile(t, rawPath), []byte("extra\trow\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	verification, err := Verify(fixture.root, fixture.result.ArtifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if verification.IsValid() || !aaReasonContains(verification.Issues, "effective pg_settings source") {
		t.Fatalf("raw effective pg_settings tamper was not independently detected: %v", verification.Issues)
	}
}

func TestAABundleOutputRejectsContainmentAliasesAndCollision(t *testing.T) {
	fixture := produceAAFixture(t)
	insideRun := filepath.Join(fixture.result.ArtifactDir, "unsafe.tar.gz")
	if _, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, insideRun, time.Unix(0, 0).UTC()); !errors.Is(err, pathguard.ErrOutputWithinSource) {
		t.Fatalf("A/A bundle output inside run was not rejected: %v", err)
	}

	existing := filepath.Join(t.TempDir(), "existing.tar.gz")
	writeAAFile(t, existing, "occupied\n")
	if _, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, existing, time.Unix(0, 0).UTC()); !errors.Is(err, pathguard.ErrOutputExists) {
		t.Fatalf("existing A/A bundle output was not rejected: %v", err)
	}

	source := t.TempDir()
	alias := filepath.Join(t.TempDir(), "source-alias")
	if err := os.Symlink(source, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	for _, test := range []struct {
		name   string
		output string
	}{
		{name: "direct child", output: filepath.Join(source, "direct.tar.gz")},
		{name: "aliased parent", output: filepath.Join(alias, "aliased.tar.gz")},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := resolveBundleOutput(source, test.output, "test source")
			if !errors.Is(err, pathguard.ErrOutputWithinSource) {
				t.Fatalf("expected output containment error, got %v", err)
			}
		})
	}
}

func TestAABundleTamperMatrixFailsClosed(t *testing.T) {
	fixture := produceAAFixture(t)
	donor := produceAAFixtureWithRunID(t, "synthetic-aa-transplant-donor")
	series := loadAASeriesForTamper(t, fixture.root, fixture.result.ArtifactDir, true)
	emptyHooksRef := filepath.ToSlash(filepath.Join(series.Trials[0].RunRef, "hooks"))
	emptyHooksPath := filepath.Join(fixture.root, filepath.FromSlash(emptyHooksRef))
	entries, err := os.ReadDir(emptyHooksPath)
	if err != nil || len(entries) != 0 {
		t.Fatalf("fixture did not bind its empty hooks directory before result finalization: entries=%v err=%v", entries, err)
	}
	archivePath := filepath.Join(t.TempDir(), "aa-calibration.tar.gz")
	bundle, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, archivePath, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		wantIssue string
		mutate    func(t *testing.T, root, runDir string)
	}{
		{
			name:      "protocol",
			wantIssue: "protocol verification failed",
			mutate: func(t *testing.T, _, runDir string) {
				var protocol Protocol
				readAAJSON(t, filepath.Join(runDir, "protocol.json"), &protocol)
				protocol.Orders[0] = "BA"
				writeAAJSON(t, filepath.Join(runDir, "protocol.json"), protocol)
			},
		},
		{
			name:      "valid protocol transplant",
			wantIssue: "protocol",
			mutate: func(t *testing.T, _, runDir string) {
				donorPath := filepath.Join(donor.result.ArtifactDir, "protocol.json")
				if err := os.WriteFile(filepath.Join(runDir, "protocol.json"), readAAFile(t, donorPath), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "result",
			wantIssue: "terminal status, conclusion, or reasons",
			mutate: func(t *testing.T, _, runDir string) {
				var result Result
				readAAJSON(t, filepath.Join(runDir, "result.json"), &result)
				result.Status = "invalid"
				writeAAJSON(t, filepath.Join(runDir, "result.json"), result)
			},
		},
		{
			name:      "block",
			wantIssue: "does not match independently reconstructed A/A block",
			mutate: func(t *testing.T, _, runDir string) {
				path := filepath.Join(runDir, "blocks", "001-ab.json")
				var block Block
				readAAJSON(t, path, &block)
				block.Status = "invalid"
				writeAAJSON(t, path, block)
			},
		},
		{
			name:      "series",
			wantIssue: "arm_a series result digest mismatch",
			mutate: func(t *testing.T, root, runDir string) {
				var result Result
				readAAJSON(t, filepath.Join(runDir, "result.json"), &result)
				path := filepath.Join(root, filepath.FromSlash(result.ArmA.Ref), "result.json")
				var series benchmarkrun.Series
				readAAJSON(t, path, &series)
				series.Subject = "forged-subject"
				writeAAJSON(t, path, series)
			},
		},
		{
			name:      "valid arm reference transplant",
			wantIssue: "arm_a series reference identity is invalid",
			mutate: func(t *testing.T, _, runDir string) {
				var result Result
				path := filepath.Join(runDir, "result.json")
				readAAJSON(t, path, &result)
				result.ArmA = result.ArmB
				writeAAJSON(t, path, result)
			},
		},
		{
			name:      "linked trial",
			wantIssue: "series invalid",
			mutate: func(t *testing.T, root, runDir string) {
				series := loadAASeriesForTamper(t, root, runDir, true)
				path := filepath.Join(root, filepath.FromSlash(series.Trials[0].RunRef), "verdict.json")
				var verdict runstate.Verdict
				readAAJSON(t, path, &verdict)
				verdict.Message = "forged linked trial"
				writeAAJSON(t, path, verdict)
			},
		},
		{
			name:      "valid linked trial directory transplant",
			wantIssue: "linked run",
			mutate: func(t *testing.T, root, runDir string) {
				armA := loadAASeriesForTamper(t, root, runDir, true)
				armB := loadAASeriesForTamper(t, root, runDir, false)
				armAPath := filepath.Join(root, filepath.FromSlash(armA.Trials[0].RunRef))
				armBPath := filepath.Join(root, filepath.FromSlash(armB.Trials[0].RunRef))
				backup := filepath.Join(t.TempDir(), "original-arm-a-trial")
				if err := os.Rename(armAPath, backup); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(armBPath, armAPath); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "qualification",
			wantIssue: "before A/A qualification invalid",
			mutate: func(t *testing.T, _, runDir string) {
				path := filepath.Join(runDir, "qualification", "before.json")
				var artifact benchmarkqualify.Artifact
				readAAJSON(t, path, &artifact)
				artifact.Verdict = benchmarkqualify.VerdictUnqualified
				writeAAJSON(t, path, artifact)
			},
		},
		{
			name:      "qualification required false field omitted",
			wantIssue: "before A/A qualification parse failed",
			mutate: func(t *testing.T, _, runDir string) {
				path := filepath.Join(runDir, "qualification", "before.json")
				var document map[string]any
				readAAJSON(t, path, &document)
				assurance, ok := document["assurance"].(map[string]any)
				if !ok {
					t.Fatalf("qualification assurance is not an object: %#v", document["assurance"])
				}
				delete(assurance, "signed")
				writeAAJSON(t, path, document)
			},
		},
		{
			name:      "valid qualification bookend swap",
			wantIssue: "qualification",
			mutate: func(t *testing.T, _, runDir string) {
				beforePath := filepath.Join(runDir, "qualification", "before.json")
				afterPath := filepath.Join(runDir, "qualification", "after.json")
				before, after := readAAFile(t, beforePath), readAAFile(t, afterPath)
				if err := os.WriteFile(beforePath, after, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(afterPath, before, 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "effective settings",
			wantIssue: "effective pg_settings source",
			mutate: func(t *testing.T, root, runDir string) {
				series := loadAASeriesForTamper(t, root, runDir, true)
				trial := series.Trials[0]
				path := filepath.Join(root, filepath.FromSlash(trial.RunRef), filepath.FromSlash(trial.EffectiveSettings.Source.Path))
				if err := os.WriteFile(path, append(readAAFile(t, path), []byte("extra\trow\n")...), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "native toolchain",
			wantIssue: "native A/A toolchain snapshot is invalid",
			mutate: func(t *testing.T, _, runDir string) {
				path := filepath.Join(runDir, "toolchain", "bin", "psql")
				if err := os.WriteFile(path, append(readAAFile(t, path), byte('x')), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "inventory digest",
			wantIssue: "file digest mismatch",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				inventory.Files[0].Digest = "sha256:" + strings.Repeat("f", 64)
				writeAAJSON(t, filepath.Join(root, BundleInventoryName), inventory)
			},
		},
		{
			name:      "extra file",
			wantIssue: "file count mismatch",
			mutate: func(t *testing.T, root, _ string) {
				writeAAFile(t, filepath.Join(root, "unexpected.txt"), "not inventoried\n")
			},
		},
		{
			name:      "missing file",
			wantIssue: "references missing file",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				if err := os.Remove(filepath.Join(root, filepath.FromSlash(inventory.Files[0].Path))); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "duplicate inventory path",
			wantIssue: "duplicate path",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				inventory.Files = append(inventory.Files, inventory.Files[0])
				writeAAJSON(t, filepath.Join(root, BundleInventoryName), inventory)
			},
		},
		{
			name:      "inventory path traversal",
			wantIssue: "invalid file",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				inventory.Files[0].Path = "../outside"
				writeAAJSON(t, filepath.Join(root, BundleInventoryName), inventory)
			},
		},
		{
			name:      "unsorted inventory",
			wantIssue: "inventory is not sorted",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				inventory.Files[0], inventory.Files[1] = inventory.Files[1], inventory.Files[0]
				writeAAJSON(t, filepath.Join(root, BundleInventoryName), inventory)
			},
		},
		{
			name:      "extra directory",
			wantIssue: "directory count mismatch",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Mkdir(filepath.Join(root, "unexpected-empty"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "missing empty directory",
			wantIssue: "references missing directory",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Remove(filepath.Join(root, filepath.FromSlash(emptyHooksRef))); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "duplicate inventory directory",
			wantIssue: "duplicate directory",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				inventory.Directories = append(inventory.Directories, inventory.Directories[0])
				writeAAJSON(t, filepath.Join(root, BundleInventoryName), inventory)
			},
		},
		{
			name:      "unsorted directory inventory",
			wantIssue: "directory inventory is not sorted",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				inventory.Directories[0], inventory.Directories[1] = inventory.Directories[1], inventory.Directories[0]
				writeAAJSON(t, filepath.Join(root, BundleInventoryName), inventory)
			},
		},
		{
			name:      "inventory directory mode",
			wantIssue: "invalid directory",
			mutate: func(t *testing.T, root, _ string) {
				inventory := readAABundleInventory(t, root)
				inventory.Directories[0].Mode = 0o700
				writeAAJSON(t, filepath.Join(root, BundleInventoryName), inventory)
			},
		},
		{
			name:      "directory mode",
			wantIssue: "directory mode is not 0755",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Chmod(filepath.Join(root, filepath.FromSlash(emptyHooksRef)), 0o700); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "bundle root mode",
			wantIssue: "bundle root is not a real 0755 directory",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Chmod(root, 0o700); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "symlink",
			wantIssue: "scan A/A bundle closure",
			mutate: func(t *testing.T, root, _ string) {
				if err := os.Symlink(BundleInventoryName, filepath.Join(root, "unsafe-link")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
		},
		{
			name:      "file mode",
			wantIssue: "file mode is not 0644",
			mutate: func(t *testing.T, root, runDir string) {
				if err := os.Chmod(filepath.Join(runDir, "summary.md"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			extractRoot := t.TempDir()
			extractAABundle(t, archivePath, extractRoot)
			root := filepath.Join(extractRoot, bundle.RootName)
			runDir := filepath.Join(root, "runs", "benchmark-aa", fixture.result.RunID)
			test.mutate(t, root, runDir)
			verification, verifyErr := VerifyBundle(root, runDir)
			if verifyErr != nil {
				t.Fatal(verifyErr)
			}
			if verification.IsValid() || len(verification.Issues) == 0 {
				t.Fatalf("%s tamper unexpectedly verified: %#v", test.name, verification)
			}
			if !aaReasonContains(verification.Issues, test.wantIssue) {
				t.Fatalf("%s tamper issues omit %q: %v", test.name, test.wantIssue, verification.Issues)
			}
		})
	}
}

type aaFixture struct {
	root   string
	result Result
}

func produceAAFixture(t *testing.T) aaFixture {
	return produceAAFixtureWithRunID(t, "synthetic-aa-calibration")
}

func produceAAFixtureWithRunID(t *testing.T, runID string) aaFixture {
	t.Helper()
	root := t.TempDir()
	writeAACatalog(t, root)
	options := syntheticAAOptions(t)
	options.RunID = runID
	result, err := Run(root, speccatalog.New(root), "aa/calibration", options)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.Conclusion != DiagnosticConclusion || result.Qualification.Assessment.Status != benchmarkqualify.BookendStatusRecordedPolicyPassed || result.EffectiveSettings.Status != "verified-equal" || len(result.Blocks) != 10 {
		t.Fatalf("synthetic A/A producer did not close the contract: %#v", result)
	}
	if result.EffectiveSettings.EffectiveDifferences == nil || result.EffectiveSettings.Reasons == nil {
		t.Fatalf("successful A/A settings assessment emitted nullable arrays: %#v", result.EffectiveSettings)
	}
	if result.ArmA.RunID == result.ArmB.RunID || result.ArmA.Ref == result.ArmB.Ref || result.ArmA.Label == result.ArmB.Label {
		t.Fatalf("synthetic A/A arms are not independent populations: A=%#v B=%#v", result.ArmA, result.ArmB)
	}
	verification, err := Verify(root, result.ArtifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() {
		t.Fatalf("produced A/A fixture is invalid: %v", verification.Issues)
	}
	return aaFixture{root: root, result: result}
}

func syntheticAAOptions(t *testing.T) Options {
	t.Helper()
	memory, storage, load := 10.0, 10.0, 1.0
	return Options{
		Runtime:              "native",
		RunID:                "synthetic-aa-calibration",
		Subject:              "default-128mb",
		ArmALabel:            "replicate-a",
		ArmBLabel:            "replicate-b",
		BootstrapResamples:   1000,
		ConfidenceLevel:      0.95,
		Seed:                 42,
		MaxBookendGapSeconds: 7200,
		Qualification: benchmarkqualify.InspectOptions{
			StorageLabel:    "postgres-data",
			ClientPlacement: "same-host",
			Policy: benchmarkqualify.Policy{
				Strict: true, MinMemoryAvailablePct: &memory, MinStorageAvailablePct: &storage,
				MaxLoad1PerCPU: &load, RequiredClocksource: "tsc", RequiredGovernor: "performance",
				RequiredClientPlacement: "same-host",
			},
		},
		InspectHost: syntheticAAQualification,
		StopNativeRuntime: func(string, string, func(string) string, io.Writer, io.Writer) error {
			return nil
		},
		Now:    newAAFixtureClock(time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)),
		Stdout: io.Discard,
		Stderr: io.Discard,
		SeriesOptions: benchmarkrun.Options{
			EngineVersion: "0.3.0", EngineCommit: strings.Repeat("a", 40),
			NativeBindir: fakeAAReleaseToolchain(t), Getenv: func(string) string { return "" },
			RunExperiment: syntheticAAExperiment, VerifyRun: runverify.Verify,
		},
	}
}

func assertZeroAADiagnostics(t *testing.T, result Result) {
	t.Helper()
	diagnostics := result.Diagnostics
	if diagnostics.Status != "complete" || diagnostics.UnitsN != 5 || diagnostics.BlocksN != 10 || diagnostics.Missingness.CompleteBlocks != 10 {
		t.Fatalf("unexpected complete A/A diagnostic coverage: %#v", diagnostics)
	}
	for index, block := range result.Blocks {
		wantOrder := "AB"
		wantRoles := []string{RoleArmA, RoleArmB}
		if index%2 == 1 {
			wantOrder = "BA"
			wantRoles[0], wantRoles[1] = wantRoles[1], wantRoles[0]
		}
		if block.PlannedOrder != wantOrder || len(block.Executions) != 2 || block.Executions[0].Role != wantRoles[0] || block.Executions[1].Role != wantRoles[1] {
			t.Fatalf("block %d did not retain fixed %s execution order: %#v", index+1, wantOrder, block)
		}
	}
	for name, value := range map[string]*float64{
		"median": diagnostics.MedianEffectPct, "ci low": diagnostics.CILowPct,
		"ci high": diagnostics.CIHighPct, "ci width": diagnostics.CIWidthPct,
		"dispersion": diagnostics.DispersionMADPct, "order": diagnostics.OrderEffectPct,
		"trend": diagnostics.TimeTrendPctPerBlock,
	} {
		if value == nil || *value != 0 {
			t.Fatalf("%s diagnostic = %v, want exact retained zero", name, value)
		}
	}
	missing := diagnostics.Missingness
	if missing.ArmAMissingBlocks != 0 || missing.ArmBMissingBlocks != 0 || missing.FirstMissingBlocks != 0 || missing.SecondMissingBlocks != 0 || missing.BothMissingBlocks != 0 || missing.ABIncompleteBlocks != 0 || missing.BAIncompleteBlocks != 0 || missing.RoleAsymmetryRate != 0 || missing.PositionAsymmetryRate != 0 {
		t.Fatalf("zero-effect fixture unexpectedly has missingness: %#v", missing)
	}
}

func writeAACatalog(t *testing.T, root string) {
	t.Helper()
	writeAAFile(t, filepath.Join(root, "topologies", "single.env"), "TOPOLOGY_NAME=single\nTOPOLOGY_SERVICES=postgres\n")
	writeAAFile(t, filepath.Join(root, "experiments", "benchmarks", "pgbench.env"), "EXPERIMENT_NAME=Synthetic_A_A_benchmark\nEXPERIMENT_TOPOLOGY=single\n")
	writeAAFile(t, filepath.Join(root, "workloads", "pgbench", "tpcb.env"), "WORKLOAD_NAME=Synthetic_pgbench\nWORKLOAD_KIND=pgbench\nPGBENCH_MODE=builtin\n")
	writeAAFile(t, filepath.Join(root, "configs", "default", "postgresql.conf"), "shared_buffers = '128MB'\n")
	spec := strings.Join([]string{
		"BENCHMARK_NAME=Synthetic_counterbalanced_A_A",
		"BENCHMARK_CLASS=measurement",
		"BENCHMARK_DRIVER=pgbench",
		"BENCHMARK_EXPERIMENT_SPEC=benchmarks/pgbench",
		"BENCHMARK_WORKLOAD_SPEC=pgbench/tpcb",
		"BENCHMARK_MODE=fixed-time",
		"BENCHMARK_SCALE=1",
		"BENCHMARK_CLIENTS=2",
		"BENCHMARK_THREADS=1",
		"BENCHMARK_WARMUP_SECONDS=0",
		"BENCHMARK_MEASURE_SECONDS=30",
		"BENCHMARK_TRIALS=10",
		"BENCHMARK_MIN_VALID_TRIALS=10",
		"BENCHMARK_RESET_POLICY=rebuild-per-trial",
		"BENCHMARK_CACHE_REGIME=uncontrolled",
		"BENCHMARK_STATISTICS_RESET_POLICY=none",
		"BENCHMARK_STATISTICS_RESET_BOUNDARY=none",
		"BENCHMARK_COLLECTORS='pgbench-driver postgresql-sampler-v1'",
		"BENCHMARK_COLLECTOR_INTERVAL_SECONDS=1",
		"BENCHMARK_COLLECTOR_OVERHEAD_MODE=included-unquantified",
		"BENCHMARK_CLIENT_PLACEMENT=same-host",
		"BENCHMARK_RESOURCE_BUDGET_MODE=unbounded",
		"BENCHMARK_PRIMARY_METRIC=pgbench.tps",
		"BENCHMARK_DIRECTION=higher",
		"BENCHMARK_MAX_CV_PCT=100",
		"BENCHMARK_REGRESSION_THRESHOLD_PCT=5",
		"BENCHMARK_CONNECT_PER_TRANSACTION=0",
		"BENCHMARK_PROTOCOL=simple",
		"BENCHMARK_LOG_TRANSACTIONS=1",
		"BENCHMARK_LOG_SAMPLE_RATE=0.001",
		"BENCHMARK_ALLOWED_SUBJECT_DIFFERENCES=pg_config",
		"BENCHMARK_PG_CONFIG=default",
	}, "\n") + "\n"
	writeAAFile(t, filepath.Join(root, "benchmarks", "aa", "calibration.env"), spec)
}

func syntheticAAExperiment(root string, _ speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
	environment := aaEnvSliceMap(options.Env)
	phaseStart := options.Now().UTC()
	phaseFinish := phaseStart.Add(30 * time.Second)
	verdictStart := phaseStart.Add(time.Second)
	verdictFinish := phaseFinish.Add(-time.Second)
	runDir := filepath.Join(root, "runs", options.RunID)
	phasePath := environment["PGWORKBENCH_BENCHMARK_PHASE_FILE"]
	if phasePath == "" {
		return experimentrun.Result{}, fmt.Errorf("synthetic A/A experiment has no phase journal")
	}
	if err := writeSyntheticAAPhases(phasePath, runDir, options.RunID, environment["PGWORKBENCH_BENCHMARK_TRIAL"], phaseStart, phaseFinish); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.Mkdir(filepath.Join(runDir, "hooks"), 0o755); err != nil {
		return experimentrun.Result{}, err
	}
	effectiveSettings := strings.Join([]string{
		"run_id\tprotocol_digest\ttrial\tcaptured_at\tserver_version_num\tname\tsetting\tunit\tsource\tpending_restart\tcontext",
		strings.Join([]string{options.RunID, environment["PGWORKBENCH_AB_PROTOCOL_DIGEST"], environment["PGWORKBENCH_BENCHMARK_TRIAL"], phaseStart.Format(time.RFC3339Nano), "170009", "shared_buffers", "16384", "8kB", "configuration file", "f", "postmaster"}, "\t"),
	}, "\n") + "\n"
	effectivePath := filepath.Join(runDir, "artifacts", "benchmark", "effective-pg-settings.tsv")
	if err := os.WriteFile(effectivePath, []byte(effectiveSettings), 0o600); err != nil {
		return experimentrun.Result{}, err
	}

	experimentPath := filepath.Join(root, "experiments", "benchmarks", "pgbench.env")
	experimentDigest, err := evidence.DigestFile(experimentPath)
	if err != nil {
		return experimentrun.Result{}, err
	}
	manifest := runstate.Manifest{
		RunID: options.RunID, StartedAt: verdictStart.Format(time.RFC3339Nano),
		ExperimentSpec: experimentPath, ExperimentSpecID: input, ExperimentSpecRef: "experiments/benchmarks/pgbench.env", ExperimentSpecDigest: experimentDigest,
		SourceSpecKind: environment["PGWORKBENCH_SOURCE_SPEC_KIND"], SourceSpecID: environment["PGWORKBENCH_SOURCE_SPEC_ID"], SourceSpecRef: environment["PGWORKBENCH_SOURCE_SPEC_REF"], SourceSpecDigest: environment["PGWORKBENCH_SOURCE_SPEC_DIGEST"],
		ExecutionParametersDigest: runstate.EffectiveParametersDigest(func(key string) string { return environment[key] }),
		Runtime:                   options.Runtime, EngineVersion: options.EngineVersion, EngineCommit: options.EngineCommit,
		PackID: options.PackID, PackVersion: options.PackVersion, PackDigest: options.PackDigest,
		RuntimeFingerprintStatus: runstate.RuntimeFingerprintObserved, RuntimeFingerprintTarget: "primary", RuntimeOS: "linux", RuntimeArch: "amd64",
		PostgresServerVersionNum: "170009", PostgresServerMajor: "17", RuntimeFingerprintAt: verdictStart.Format(time.RFC3339Nano),
		ExperimentName: "Synthetic A/A benchmark trial", ExperimentTopology: environment["EXPERIMENT_TOPOLOGY"], ExperimentPGConfig: environment["EXPERIMENT_PG_CONFIG"],
		Profile: environment["EXPERIMENT_PROFILE"], DatasetSpec: environment["EXPERIMENT_DATASET_SPEC"], ProfileSize: environment["EXPERIMENT_PROFILE_SIZE"], WorkloadSpec: environment["EXPERIMENT_WORKLOAD_SPEC"],
		BackgroundSpecs: environment["EXPERIMENT_BACKGROUND_SPECS"], MetricsEnabled: environment["EXPERIMENT_METRICS"], MetricsSamples: environment["EXPERIMENT_METRICS_SAMPLES"],
	}
	if err := runstate.WriteManifest(runDir, manifest); err != nil {
		return experimentrun.Result{}, err
	}
	if err := runstate.WriteVerdict(runDir, runstate.Verdict{RunID: options.RunID, Status: runstate.VerdictStatusPassed, Message: "synthetic A/A benchmark trial passed", StartedAt: verdictStart.Format(time.RFC3339Nano), FinishedAt: verdictFinish.Format(time.RFC3339Nano), ExperimentSpecID: input}); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.MkdirAll(filepath.Join(runDir, "driver", "pgbench-raw"), 0o755); err != nil {
		return experimentrun.Result{}, err
	}
	metricTimes := make([]string, int(phaseFinish.Sub(phaseStart)/time.Second)+1)
	for index := range metricTimes {
		metricTimes[index] = phaseStart.Add(time.Duration(index) * time.Second).Format(time.RFC3339Nano)
	}
	if err := os.WriteFile(filepath.Join(runDir, "metrics.csv"), metricstest.CSV(metricTimes, "postgres"), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	summary := strings.Join([]string{
		"pgbench (17.9, server 17.9)",
		"transaction type: <builtin: TPC-B (sort of)>",
		"scaling factor: 1", "query mode: simple", "number of clients: 2", "number of threads: 1", "maximum number of tries: 1", "duration: 30 s",
		"number of transactions actually processed: 3000", "number of failed transactions: 0 (0.000%)", "latency average = 20.000000 ms", "initial connection time = 2.000 ms", "tps = 100.000000 (without initial connection time)",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "driver", "pgbench-summary.log"), []byte(summary), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.WriteFile(filepath.Join(runDir, "stdout.log"), []byte(fmt.Sprintf("pgworkbench_benchmark_target=direct-postgres endpoint_contract=pgworkbench.pgbench-target/direct-postgres/v1 driver_service=native-host endpoint_host=%s endpoint_port=%s driver_image_id=not-applicable target_image_id=not-applicable\n", environment["POSTGRES_HOST"], environment["POSTGRES_PORT"])), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	rawLog := fmt.Sprintf("0 1 100 0 %d 780769\n1 1 200 0 %d 781111\n", phaseStart.Unix(), phaseStart.Unix())
	if err := os.WriteFile(filepath.Join(runDir, "driver", "pgbench-raw", "pgbench_log.1"), []byte(rawLog), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	return experimentrun.Result{
		SchemaVersion: experimentrun.SchemaVersion, ExperimentSpec: input, ExperimentName: "Synthetic A/A benchmark trial",
		SpecPath: experimentPath, SpecSHA256: experimentDigest, Runtime: options.Runtime, Topology: "single", RunID: options.RunID, RunDir: runDir,
		EngineVersion: options.EngineVersion, EngineCommit: options.EngineCommit, StartedAt: verdictStart.Format(time.RFC3339Nano), FinishedAt: verdictFinish.Format(time.RFC3339Nano),
		DurationMS: verdictFinish.Sub(verdictStart).Milliseconds(), ExitCode: 0, Status: "passed",
	}, nil
}

func syntheticAAFailedExperiment(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
	result, err := syntheticAAExperiment(root, catalog, input, options)
	if err != nil {
		return result, err
	}
	environment := aaEnvSliceMap(options.Env)
	phasePath := environment["PGWORKBENCH_BENCHMARK_PHASE_FILE"]
	content, err := os.ReadFile(phasePath)
	if err != nil {
		return result, err
	}
	lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	found := false
	for index, line := range lines {
		if strings.Contains(line, "\tcleanup\tpassed\t") {
			lines[index] = strings.TrimSuffix(strings.Replace(line, "\tcleanup\tpassed\t", "\tcleanup\tfailed\t", 1), "\t") + "\tsynthetic failure"
			found = true
			break
		}
	}
	if !found {
		return result, fmt.Errorf("synthetic A/A cleanup phase was not found")
	}
	failedPhases := []byte(strings.Join(lines, "\n") + "\n")
	for _, path := range []string{phasePath, filepath.Join(root, "runs", options.RunID, "artifacts", "benchmark", "phases.tsv")} {
		if err := os.WriteFile(path, failedPhases, 0o600); err != nil {
			return result, err
		}
	}
	if err := runstate.WriteVerdict(filepath.Join(root, "runs", options.RunID), runstate.Verdict{
		RunID: options.RunID, Status: runstate.VerdictStatusFailed, Message: "synthetic A/A benchmark trial failed",
		StartedAt: result.StartedAt, FinishedAt: result.FinishedAt, ExperimentSpecID: input, WorkloadExit: 1,
	}); err != nil {
		return result, err
	}
	result.Status = "failed"
	result.ExitCode = 1
	return result, fmt.Errorf("synthetic A/A trial failure")
}

func fakeAAReleaseToolchain(t *testing.T) string {
	t.Helper()
	bindir := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bindir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range nativetoolchain.RequiredExecutableNames() {
		if err := os.WriteFile(filepath.Join(bindir, name), []byte("#!/bin/sh\necho '"+name+" (PostgreSQL) synthetic-aa'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bindir
}

func syntheticAAQualification(options benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
	if options.StorageLabel != "postgres-data" || options.ClientPlacement != "same-host" || options.Policy.MinMemoryAvailablePct == nil || *options.Policy.MinMemoryAvailablePct != 10 || options.Policy.MinStorageAvailablePct == nil || *options.Policy.MinStorageAvailablePct != 10 || options.Policy.MaxLoad1PerCPU == nil || *options.Policy.MaxLoad1PerCPU != 1 || options.Policy.RequiredClocksource != "tsc" || options.Policy.RequiredGovernor != "performance" || options.Policy.RequiredClientPlacement != "same-host" {
		return benchmarkqualify.Artifact{}, fmt.Errorf("unexpected synthetic A/A qualification protocol")
	}
	logicalCPUs, total, available, runnable, processes := uint64(8), uint64(1000), uint64(800), uint64(1), uint64(100)
	memoryPct, storagePct, load, loadPerCPU, loadHeadroom := 80.0, 80.0, 0.8, 0.1, 90.0
	snapshot := benchmarkqualify.Snapshot{
		Platform: benchmarkqualify.PlatformSnapshot{OS: aaObservedString("linux", "runtime"), Architecture: aaObservedString("amd64", "runtime"), Kernel: aaObservedString("6.1.0-synthetic", "procfs")},
		CPU:      benchmarkqualify.CPUSnapshot{Model: aaObservedString("Synthetic-CPU", "procfs"), LogicalCPUs: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &logicalCPUs, Source: "runtime"}},
		Memory:   benchmarkqualify.CapacitySnapshot{TotalBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &total, Source: "procfs"}, AvailableBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &available, Source: "procfs"}, AvailablePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &memoryPct, Source: "derived"}},
		Storage:  benchmarkqualify.StorageSnapshot{Label: "postgres-data", Filesystem: aaObservedString("ext4", "statfs"), TotalBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &total, Source: "statfs"}, AvailableBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &available, Source: "statfs"}, AvailablePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &storagePct, Source: "derived"}},
		Clock:    benchmarkqualify.ClockSnapshot{Clocksource: aaObservedString("tsc", "sysfs")}, Power: benchmarkqualify.PowerSnapshot{Governors: benchmarkqualify.StringListObservation{Availability: benchmarkqualify.AvailabilityObserved, Values: []string{"performance"}, Source: "sysfs"}},
		Thermal: benchmarkqualify.ThermalSnapshot{MaxCelsius: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityUnavailable, Source: "sysfs"}}, Client: benchmarkqualify.ClientSnapshot{Placement: aaObservedString("same-host", "operator")},
		Interference: benchmarkqualify.InterferenceSnapshot{Load1: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &load, Source: "procfs"}, Load1PerCPU: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &loadPerCPU, Source: "derived"}, RunnableProcesses: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &runnable, Source: "procfs"}, ProcessCount: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &processes, Source: "procfs"}},
		Headroom:     benchmarkqualify.HeadroomSnapshot{LoadCapacityPct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &loadHeadroom, Source: "derived"}, MemoryPct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &memoryPct, Source: "derived"}, StoragePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &storagePct, Source: "derived"}},
	}
	artifact := benchmarkqualify.Artifact{
		SchemaVersion: benchmarkqualify.SchemaVersion, ArtifactType: benchmarkqualify.ArtifactType, CollectorVersion: benchmarkqualify.CollectorVersion,
		RecordedAt: options.RecordedAt.UTC().Format(time.RFC3339Nano),
		Assurance:  benchmarkqualify.Assurance{EvidenceOrigin: benchmarkqualify.EvidenceOriginOperatorRecorded, Signed: false, DigestPurpose: benchmarkqualify.DigestPurposeIntegrityOnly, VerificationScope: benchmarkqualify.VerificationScopeRecordedOnly},
		Snapshot:   snapshot, Policy: options.Policy,
		Checks: []benchmarkqualify.Check{
			{Gate: "min_memory_available_pct", Status: benchmarkqualify.CheckPassed, Observation: "80", Requirement: ">= 10"},
			{Gate: "min_storage_available_pct", Status: benchmarkqualify.CheckPassed, Observation: "80", Requirement: ">= 10"},
			{Gate: "max_load_1m_per_cpu", Status: benchmarkqualify.CheckPassed, Observation: "0.1", Requirement: "<= 1"},
			{Gate: "required_clocksource", Status: benchmarkqualify.CheckPassed, Observation: "tsc", Requirement: "= tsc"},
			{Gate: "required_governor", Status: benchmarkqualify.CheckPassed, Observation: "[performance]", Requirement: "contains performance"},
			{Gate: "required_client_placement", Status: benchmarkqualify.CheckPassed, Observation: "same-host", Requirement: "= same-host"},
		}, Verdict: benchmarkqualify.VerdictQualified, Reasons: []string{},
	}
	var err error
	artifact.SnapshotDigest, err = aaJSONDigest(artifact.Snapshot)
	if err != nil {
		return benchmarkqualify.Artifact{}, err
	}
	digestView := artifact
	digestView.Digest = ""
	artifact.Digest, err = aaJSONDigest(digestView)
	if err != nil {
		return benchmarkqualify.Artifact{}, err
	}
	if checked := benchmarkqualify.Verify(artifact); !checked.Valid {
		return benchmarkqualify.Artifact{}, fmt.Errorf("synthetic qualification fixture is invalid: %s", strings.Join(checked.Issues, "; "))
	}
	return artifact, nil
}

func writeSyntheticAAPhases(path, runDir, runID, trial string, started, finished time.Time) error {
	start, finish := started.Format(time.RFC3339Nano), finished.Format(time.RFC3339Nano)
	prefix := runID + "\t" + trial + "\t"
	content := strings.Join([]string{
		fmt.Sprintf("%s1\tpreflight\tpassed\t%s\t%s\t", prefix, start, start),
		fmt.Sprintf("%s2\tprepare\tpassed\t%s\t%s\t", prefix, start, start),
		fmt.Sprintf("%s3\tstabilize\tskipped\t%s\t%s\tno stabilization gate declared", prefix, start, start),
		fmt.Sprintf("%s4\tpre-warmup-control\tskipped\t%s\t%s\tprotocol controls are not enabled", prefix, start, start),
		fmt.Sprintf("%s5\twarmup\tskipped\t%s\t%s\tzero warmup duration", prefix, start, start),
		fmt.Sprintf("%s6\tpre-measure-control\tskipped\t%s\t%s\tprotocol controls are not enabled", prefix, start, start),
		fmt.Sprintf("%s7\tmeasure\tpassed\t%s\t%s\t", prefix, start, finish),
		fmt.Sprintf("%s8\tcooldown\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s9\tvalidate\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s10\tcollect\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s11\tcleanup\tpassed\t%s\t%s\t", prefix, finish, finish),
	}, "\n") + "\n"
	primary := filepath.Join(runDir, "artifacts", "benchmark", "phases.tsv")
	if err := os.MkdirAll(filepath.Dir(primary), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	return os.WriteFile(primary, []byte(content), 0o600)
}

func newAAFixtureClock(initial time.Time) func() time.Time {
	current := initial
	return func() time.Time {
		value := current
		current = current.Add(time.Minute)
		return value
	}
}

func aaEnvSliceMap(values []string) map[string]string {
	result := make(map[string]string, len(values))
	for _, value := range values {
		key, item, ok := strings.Cut(value, "=")
		if ok {
			result[key] = item
		}
	}
	return result
}

func aaObservedString(value, source string) benchmarkqualify.StringObservation {
	return benchmarkqualify.StringObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: value, Source: source}
}

func aaJSONDigest(value any) (string, error) {
	content, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

func readAABundleInventory(t *testing.T, root string) BundleInventory {
	t.Helper()
	var inventory BundleInventory
	readAAJSON(t, filepath.Join(root, BundleInventoryName), &inventory)
	if len(inventory.Files) < 2 {
		t.Fatalf("bundle inventory is too small for tamper tests: %#v", inventory)
	}
	return inventory
}

func loadAASeriesForTamper(t *testing.T, root, runDir string, armA bool) benchmarkrun.Series {
	t.Helper()
	var result Result
	readAAJSON(t, filepath.Join(runDir, "result.json"), &result)
	reference := result.ArmB.Ref
	if armA {
		reference = result.ArmA.Ref
	}
	var series benchmarkrun.Series
	readAAJSON(t, filepath.Join(root, filepath.FromSlash(reference), "result.json"), &series)
	if len(series.Trials) == 0 || series.Trials[0].EffectiveSettings == nil {
		t.Fatalf("series has no trial evidence: %#v", series)
	}
	return series
}

func readAAJSON(t *testing.T, path string, value any) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, value); err != nil {
		t.Fatal(err)
	}
}

func readAAFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func writeAAJSON(t *testing.T, path string, value any) {
	t.Helper()
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(content, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeAAFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func extractAABundle(t *testing.T, archivePath, destination string) {
	t.Helper()
	file, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(header.Name, "/")
		if !evidence.IsPortablePath(name) {
			t.Fatalf("archive contains unsafe path %q", header.Name)
		}
		target := filepath.Join(destination, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			_, copyErr := io.Copy(output, reader)
			closeErr := output.Close()
			if copyErr != nil || closeErr != nil {
				t.Fatalf("extract %s: copy=%v close=%v", header.Name, copyErr, closeErr)
			}
		default:
			t.Fatalf("archive contains unsupported entry %q type %d", header.Name, header.Typeflag)
		}
	}
}

func TestAAWithholdsUnverifiedCalibration(t *testing.T) {
	root := t.TempDir()
	writeAACatalog(t, root)
	opts := syntheticAAOptions(t)
	calls := 0
	opts.InspectHost = func(o benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
		calls++
		if calls == 2 {
			writeAAFile(t, filepath.Join(root, "runs", "benchmark-aa", opts.RunID, "protocol.json"), "{}")
		}
		return syntheticAAQualification(o)
	}
	result, err := Run(root, speccatalog.New(root), "aa/calibration", opts)
	if err == nil || !strings.Contains(err.Error(), "protocol.json") {
		t.Fatalf("expected protocol failure, got %v", err)
	}
	if result.Status != "invalid" || result.Diagnostics.MedianEffectPct != nil || result.ArtifactDir == "" {
		t.Fatalf("returned %s with diagnostics %s despite %v", result.Status, result.Diagnostics.Status, err)
	}
}
