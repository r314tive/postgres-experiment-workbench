package benchmarkstudy

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestStudyRunProducesIndependentRelocatableEvidence(t *testing.T) {
	fixture := newRuntimeFixture(t)
	var seen []string
	cleanup := 0
	fixture.options.SeriesOptions.RunExperiment = func(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
		seen = append(seen, runtimeEnvMap(options.Env)["EXPERIMENT_PG_CONFIG"])
		return runtimeExperiment(root, catalog, input, options)
	}
	fixture.options.StopNativeRuntime = func(string, string, func(string) string, io.Writer, io.Writer) error { cleanup++; return nil }
	result, err := fixture.run()
	if err != nil {
		t.Fatalf("study run: %v", err)
	}
	if result.Status != "completed" || result.Decision != "regressed" {
		t.Fatalf("terminal result: %#v", result)
	}
	var protocol Protocol
	readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "protocol.json"), &protocol)
	var want []string
	for _, unit := range protocol.Preview.Schedule {
		for _, order := range unit.Orders {
			if order == "AB" {
				want = append(want, "default", "candidate")
			} else {
				want = append(want, "candidate", "default")
			}
		}
	}
	if strings.Join(seen, ",") != strings.Join(want, ",") || cleanup != len(want) {
		t.Fatalf("executed %v cleanup %d, want %v", seen, cleanup, want)
	}
	checked, err := Verify(fixture.root, result.ArtifactDir)
	if err != nil || !checked.IsValid() {
		t.Fatalf("independent verify: %v: %v", err, checked.Issues)
	}
	parent := t.TempDir()
	relocated := filepath.Join(parent, result.RunID)
	if err := artifactbundle.CopyTree(result.ArtifactDir, relocated); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	checked, err = Verify(t.TempDir(), relocated)
	if err != nil || !checked.IsValid() {
		t.Fatalf("offline relocated verify: %v: %v", err, checked.Issues)
	}
}

func readRuntimeJSON(t *testing.T, path string, target any) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, target); err != nil {
		t.Fatal(err)
	}
}

func TestStudyRunDockerUsesFreshRuntimeEvidenceWithoutNativeCleanup(t *testing.T) {
	fixture := newRuntimeFixture(t, "docker")
	fixture.options.StopNativeRuntime = func(string, string, func(string) string, io.Writer, io.Writer) error {
		t.Fatal("Docker called native cleanup")
		return nil
	}
	result, err := fixture.run()
	if err != nil || result.Status != "completed" {
		t.Fatalf("Docker fixture: %v status=%s", err, result.Status)
	}
	verified, err := Verify(fixture.root, result.ArtifactDir)
	if err != nil || !verified.IsValid() {
		t.Fatalf("Docker verifier: %v %v", err, verified.Issues)
	}
}

func TestStudyRunRetainsFailedExecutionPrefixWithoutReplacement(t *testing.T) {
	for _, failAt := range []int{1, 2, 7, 20} {
		t.Run(fmt.Sprint(failAt), func(t *testing.T) {
			fixture := newRuntimeFixture(t)
			calls, cleanup := 0, 0
			fixture.options.SeriesOptions.RunExperiment = func(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
				calls++
				if calls == failAt {
					return runtimeFailedExperiment(root, catalog, input, options)
				}
				return runtimeExperiment(root, catalog, input, options)
			}
			fixture.options.StopNativeRuntime = func(string, string, func(string) string, io.Writer, io.Writer) error { cleanup++; return nil }
			result, err := fixture.run()
			if err == nil || result.Status == "completed" || result.Decision != "inconclusive" {
				t.Fatalf("failure escaped terminal policy: err=%v status=%s decision=%s", err, result.Status, result.Decision)
			}
			if calls != failAt || cleanup != failAt {
				t.Fatalf("calls=%d cleanup=%d want %d", calls, cleanup, failAt)
			}
			var journal ExecutionJournal
			readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "execution.json"), &journal)
			if len(journal.Attempts) != failAt || journal.TerminalError == "" || journal.Attempts[failAt-1].TrialStatus != "failed" {
				t.Fatalf("failure journal: %#v", journal)
			}
			verified, verifyErr := Verify(fixture.root, result.ArtifactDir)
			if verifyErr != nil || !verified.IsValid() {
				t.Fatalf("failed artifact did not remain verifiable: runerr=%v verify=%v issues=%v", err, verifyErr, verified.Issues)
			}
		})
	}
}

func TestStudyRunLastCleanupFailureClosesInference(t *testing.T) {
	fixture := newRuntimeFixture(t)
	cleanup := 0
	fixture.options.StopNativeRuntime = func(string, string, func(string) string, io.Writer, io.Writer) error {
		cleanup++
		if cleanup == 4*fixture.design.Design.V2.SampleSize.FixedUnits {
			return fmt.Errorf("synthetic external cleanup failure")
		}
		return nil
	}
	result, err := fixture.run()
	if err == nil || result.Status == "completed" || result.Decision != "inconclusive" {
		t.Fatalf("cleanup error escaped: err=%v status=%s decision=%s", err, result.Status, result.Decision)
	}
	var journal ExecutionJournal
	readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "execution.json"), &journal)
	last := journal.Attempts[len(journal.Attempts)-1]
	if last.TrialStatus != "passed" || !strings.Contains(last.Error, "external cleanup failure") || journal.TerminalError == "" {
		t.Fatalf("cleanup journal: %#v", journal)
	}
	var baseline, candidate benchmarkrun.Series
	readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "evidence", filepath.FromSlash(result.Baseline.Ref), "result.json"), &baseline)
	readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "evidence", filepath.FromSlash(result.Candidate.Ref), "result.json"), &candidate)
	if baseline.Status != "passed" || candidate.Status != "passed" {
		t.Fatalf("fixture must isolate external cleanup failure: %s %s", baseline.Status, candidate.Status)
	}
	verified, verifyErr := Verify(fixture.root, result.ArtifactDir)
	if verifyErr != nil || !verified.IsValid() {
		t.Fatalf("cleanup artifact verify: %v %v (run %v)", verifyErr, verified.Issues, err)
	}
}

func TestStudyRunNativeIdentityDriftStopsBeforeNextTrial(t *testing.T) {
	fixture := newRuntimeFixture(t)
	cleanup, calls := 0, 0
	fixture.options.SeriesOptions.RunExperiment = func(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
		calls++
		return runtimeExperiment(root, catalog, input, options)
	}
	fixture.options.StopNativeRuntime = func(string, string, func(string) string, io.Writer, io.Writer) error {
		cleanup++
		if cleanup == 1 {
			path := filepath.Join(fixture.options.SeriesOptions.NativeBindir, "pgbench")
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(path, append(content, []byte("# synthetic identity drift\n")...), 0o755)
		}
		return nil
	}
	result, err := fixture.run()
	if err == nil || result.Status == "completed" || result.Decision != "inconclusive" {
		t.Fatalf("identity drift escaped: %v %#v", err, result)
	}
	if calls != 1 || cleanup != 1 {
		t.Fatalf("identity drift ran extra trials: calls=%d cleanup=%d", calls, cleanup)
	}
	var journal ExecutionJournal
	readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "execution.json"), &journal)
	if len(journal.Attempts) != 2 || journal.Attempts[1].TrialRunID != "" || journal.Attempts[1].Trial != 1 || journal.TerminalError == "" {
		t.Fatalf("drift journal: %#v", journal)
	}
	if !strings.Contains(journal.TerminalError, "cleanup not attempted because toolchain identity changed; manual cleanup required") {
		t.Fatalf("identity failure omitted manual cleanup requirement: %#v", journal)
	}
	verified, verifyErr := Verify(fixture.root, result.ArtifactDir)
	if verifyErr != nil || !verified.IsValid() {
		t.Fatalf("drift artifact verify: %v %v (run %v)", verifyErr, verified.Issues, err)
	}
}

func TestStudyRunChangedPgCtlIsNeverExecutedForCleanup(t *testing.T) {
	fixture := newRuntimeFixture(t)
	calls, cleanup := 0, 0
	marker := filepath.Join(fixture.root, "untrusted-pg-ctl-executed")
	fixture.options.SeriesOptions.RunExperiment = func(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
		calls++
		result, err := runtimeExperiment(root, catalog, input, options)
		if err != nil {
			return result, err
		}
		path := filepath.Join(fixture.options.SeriesOptions.NativeBindir, "pg_ctl")
		content, err := os.ReadFile(path)
		if err != nil {
			return result, err
		}
		probe := "printf invoked > '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\n"
		return result, os.WriteFile(path, append(content, []byte(probe)...), 0o755)
	}
	fixture.options.StopNativeRuntime = func(string, string, func(string) string, io.Writer, io.Writer) error {
		cleanup++
		return fmt.Errorf("must not run rejected pg_ctl")
	}
	result, err := fixture.run()
	if _, markerErr := os.Lstat(marker); !os.IsNotExist(markerErr) {
		t.Fatalf("changed pg_ctl was executed despite rejection: %v (run %v)", markerErr, err)
	}
	if err == nil || result.Status == "completed" || result.Decision != "inconclusive" {
		t.Fatalf("post-trial identity drift escaped: %v status=%s decision=%s", err, result.Status, result.Decision)
	}
	if calls != 1 || cleanup != 0 {
		t.Fatalf("changed pg_ctl reached cleanup or another trial: calls=%d cleanup=%d", calls, cleanup)
	}
	var journal ExecutionJournal
	readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "execution.json"), &journal)
	if len(journal.Attempts) != 1 || !strings.Contains(journal.TerminalError, "cleanup not attempted because toolchain identity changed; manual cleanup required") {
		t.Fatalf("changed pg_ctl journal lost the explicit manual cleanup requirement: %#v", journal)
	}
	verified, verifyErr := Verify(fixture.root, result.ArtifactDir)
	if verifyErr != nil || !verified.IsValid() {
		t.Fatalf("changed pg_ctl artifact verify: %v %v (run %v)", verifyErr, verified.Issues, err)
	}
}

func TestStudyRunKnownPgCtlChangeIsRejectedBeforeAnyExecution(t *testing.T) {
	for _, boundary := range []string{"admission", "reservation"} {
		t.Run(boundary, func(t *testing.T) {
			fixture := newRuntimeFixture(t)
			marker := filepath.Join(fixture.root, "rejected-initial-probe")
			mutate := func() {
				path := filepath.Join(fixture.options.SeriesOptions.NativeBindir, "pg_ctl")
				content, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				probe := "printf invoked > '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\n"
				if err := os.WriteFile(path, append(content, []byte(probe)...), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if boundary == "admission" {
				mutate()
			} else {
				fixture.options.InspectHost = func(options benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
					mutate()
					return runtimeQualification(options)
				}
			}
			calls, cleanup := 0, 0
			fixture.options.SeriesOptions.RunExperiment = func(string, speccatalog.Catalog, string, experimentrun.Options) (experimentrun.Result, error) {
				calls++
				return experimentrun.Result{}, fmt.Errorf("unexpected runtime")
			}
			fixture.options.StopNativeRuntime = func(string, string, func(string) string, io.Writer, io.Writer) error {
				cleanup++
				return fmt.Errorf("unexpected cleanup")
			}
			result, err := fixture.run()
			if err == nil || result.Status == "completed" || calls != 0 || cleanup != 0 {
				t.Fatalf("changed initial bytes escaped: err=%v calls=%d cleanup=%d", err, calls, cleanup)
			}
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Fatalf("rejected initial binary was invoked: %v", err)
			}
		})
	}
}

func TestStudyRunChangingInputAfterReservationNeverExecutes(t *testing.T) {
	fixture := newRuntimeFixture(t)
	calls := 0
	fixture.options.SeriesOptions.RunExperiment = func(string, speccatalog.Catalog, string, experimentrun.Options) (experimentrun.Result, error) {
		calls++
		return experimentrun.Result{}, fmt.Errorf("must not execute changed input")
	}
	fixture.options.InspectHost = func(options benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
		writeRuntimeFile(t, filepath.Join(fixture.root, "configs", "candidate", "postgresql.conf"), "shared_buffers = '512MB'\n")
		return runtimeQualification(options)
	}
	result, err := fixture.run()
	if err == nil || calls != 0 || result.ArtifactDir == "" {
		t.Fatalf("changed input escaped admission: err=%v calls=%d result=%#v", err, calls, result)
	}
	var journal ExecutionJournal
	readRuntimeJSON(t, filepath.Join(result.ArtifactDir, "execution.json"), &journal)
	if len(journal.Attempts) != 0 || journal.TerminalError == "" {
		t.Fatalf("changing-source journal: %#v", journal)
	}
	if _, err := os.Lstat(filepath.Join(result.ArtifactDir, "result.json")); !os.IsNotExist(err) {
		t.Fatalf("pre-execution failure published a result: %v", err)
	}
}

func TestStudyJournalUpdatesAreCompleteAndRejectUnsafeTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "execution.json")
	journal := ExecutionJournal{SchemaVersion: ExecutionSchemaVersion, ProtocolDigest: "sha256:" + strings.Repeat("a", 64), Attempts: []ExecutionAttempt{}}
	if err := writeJSON(path, journal); err != nil {
		t.Fatal(err)
	}
	journal.TerminalError = "terminal test failure"
	if err := replaceExecutionJournal(path, journal); err != nil {
		t.Fatal(err)
	}
	var got ExecutionJournal
	readRuntimeJSON(t, path, &got)
	if got.TerminalError != journal.TerminalError || got.Attempts == nil {
		t.Fatalf("incomplete journal replacement: %#v", got)
	}
	link := filepath.Join(t.TempDir(), "execution.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	journal.TerminalError = "must not be written"
	if err := replaceExecutionJournal(link, journal); err == nil {
		t.Fatal("symlink journal accepted")
	}
	readRuntimeJSON(t, path, &got)
	if got.TerminalError != "terminal test failure" {
		t.Fatalf("symlink target changed: %#v", got)
	}
}
