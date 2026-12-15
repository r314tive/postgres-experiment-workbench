package benchmarkstudy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

// Run executes a fresh fixed-size study. Its immutable protocol is reserved
// before either arm starts; failed and invalid attempts are never replaced.
func Run(root string, catalog speccatalog.Catalog, designInput, baselineInput, candidateInput string, options Options) (Result, error) {
	options = withRunDefaults(options)
	root, err := filepath.Abs(root)
	if err != nil {
		return Result{}, err
	}
	prepared, err := prepareRun(root, catalog, designInput, baselineInput, candidateInput, options)
	if err != nil {
		return Result{}, err
	}
	partial := Result{RunID: prepared.Protocol.RunID, ArtifactDir: prepared.Dir}
	prepared.Journal = ExecutionJournal{SchemaVersion: ExecutionSchemaVersion, ProtocolDigest: prepared.Protocol.Digest, Attempts: []ExecutionAttempt{}}
	journalPath := filepath.Join(prepared.Dir, "execution.json")
	if err := writeJSON(journalPath, prepared.Journal); err != nil {
		return partial, err
	}
	fail := func(err error) (Result, error) {
		prepared.Journal.TerminalError = err.Error()
		return partial, errors.Join(err, replaceExecutionJournal(journalPath, prepared.Journal))
	}
	beforeOptions := options.Qualification
	beforeOptions.RecordedAt = options.Now().UTC()
	before, err := options.InspectHost(beforeOptions)
	if err != nil {
		return fail(fmt.Errorf("record before study qualification: %w", err))
	}
	if err := writeRunQualification(prepared.Dir, "before", before); err != nil {
		return fail(err)
	}
	var native nativetoolchain.Installation
	if prepared.Protocol.Runtime == "native" {
		if prepared.NativeExpectedManifest == nil {
			return fail(fmt.Errorf("native study has no independently verified expected manifest"))
		}
		native = nativetoolchain.Installation{Bindir: options.SeriesOptions.NativeBindir, Manifest: *prepared.NativeExpectedManifest}
		if err := nativetoolchain.RevalidateBytesBounded(native); err != nil {
			return fail(fmt.Errorf("verify native study toolchain bytes: %w", err))
		}
		if native.Manifest.Digest != prepared.Protocol.NativeToolchainDigest {
			return fail(fmt.Errorf("native study toolchain changed after protocol reservation"))
		}
	}
	armOptions := func(suffix, subject string) benchmarkrun.Options {
		series := options.SeriesOptions
		series.Runtime = prepared.Protocol.Runtime
		series.RunID = prepared.Protocol.RunID + suffix
		series.Subject = subject
		series.Stdout, series.Stderr, series.Now = options.Stdout, options.Stderr, options.Now
		series.ABProtocolDigest = prepared.Protocol.Digest
		series.ABEffectiveSettingNames = append([]string(nil), prepared.Protocol.Preview.EffectiveSettingsNames...)
		series.SubjectDimension = "pg_config"
		series.NativeExpectedManifest = prepared.NativeExpectedManifest
		return series
	}
	baseline, err := benchmarkrun.Start(root, catalog, prepared.Baseline, armOptions("-a", "baseline"))
	if err != nil {
		return fail(fmt.Errorf("start baseline study series: %w", err))
	}
	if err := prepareEmptySeriesDirectories(baseline.Snapshot().ArtifactDir); err != nil {
		_, finishErr := baseline.Finish()
		return fail(errors.Join(err, finishErr))
	}
	candidate, err := benchmarkrun.Start(root, catalog, prepared.Candidate, armOptions("-b", "candidate"))
	if err != nil {
		_, finishErr := baseline.Finish()
		return fail(errors.Join(fmt.Errorf("start candidate study series: %w", err), finishErr))
	}
	if err := prepareEmptySeriesDirectories(candidate.Snapshot().ArtifactDir); err != nil {
		_, baselineErr := baseline.Finish()
		_, candidateErr := candidate.Finish()
		return fail(errors.Join(err, baselineErr, candidateErr))
	}
	return executePreparedStudy(root, prepared, before, baseline, candidate, native, options)
}

// The series verifier requires these directories even when a schedule stops
// before an arm's first trial. Start otherwise creates them lazily per trial.
func prepareEmptySeriesDirectories(dir string) error {
	for _, name := range []string{"trials", "driver-logs"} {
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o755); err != nil && !os.IsExist(err) {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("study series %s directory is unsafe", name)
		}
	}
	return nil
}

func executePreparedStudy(root string, prepared preparedRun, before benchmarkqualify.Artifact, baseline, candidate *benchmarkrun.Execution, native nativetoolchain.Installation, options Options) (Result, error) {
	partial := Result{RunID: prepared.Protocol.RunID, ArtifactDir: prepared.Dir}
	journalPath := filepath.Join(prepared.Dir, "execution.json")
	fail := func(err error) (Result, error) {
		prepared.Journal.TerminalError = err.Error()
		return partial, errors.Join(err, replaceExecutionJournal(journalPath, prepared.Journal))
	}
	arm := func(role string, execution *benchmarkrun.Execution) benchmarkpaired.ExecutionArm {
		return benchmarkpaired.ExecutionArm{Role: role, Execute: func() (benchmarkrun.Trial, error) {
			expectedTrial := execution.ExecutedTrials() + 1
			var trial benchmarkrun.Trial
			var attemptErr error
			var preIdentityErr error
			if prepared.Protocol.Runtime == "native" {
				preIdentityErr = nativetoolchain.RevalidateBytesBounded(native)
				attemptErr = preIdentityErr
			}
			if attemptErr == nil {
				trial, attemptErr = execution.ExecuteTrial()
			} else {
				trial = benchmarkrun.Trial{Trial: expectedTrial, Status: "invalid"}
			}
			if prepared.Protocol.Runtime == "native" {
				identityErr := preIdentityErr
				if identityErr == nil {
					identityErr = nativetoolchain.RevalidateBytesBounded(native)
				}
				if identityErr != nil {
					// Cleanup itself executes pg_ctl. Rejected toolchain bytes
					// must never become executable merely to stop the runtime.
					attemptErr = errors.Join(attemptErr, identityErr, fmt.Errorf("cleanup not attempted because toolchain identity changed; manual cleanup required"))
				} else if trial.RunID != "" {
					attemptErr = errors.Join(attemptErr, options.StopNativeRuntime(root, native.Bindir, options.SeriesOptions.Getenv, options.Stdout, options.Stderr))
				} else {
					attemptErr = errors.Join(attemptErr, fmt.Errorf("cleanup not attempted after pre-trial failure; manual cleanup may be required"))
				}
			}
			// Pre-trial identity drift can return an invalid observation without
			// appending a series trial. Such a halt cannot consume schedule slots.
			if trial.RunID == "" {
				attemptErr = errors.Join(attemptErr, fmt.Errorf("%s trial did not create a retained run", role))
			}
			sequence := len(prepared.Journal.Attempts) + 1
			attempt := ExecutionAttempt{Sequence: sequence, Block: (sequence-1)/2 + 1, Position: (sequence-1)%2 + 1, Role: role, Trial: expectedTrial, TrialRunID: trial.RunID, TrialStatus: trial.Status}
			if attemptErr != nil {
				attempt.Error = attemptErr.Error()
			}
			prepared.Journal.Attempts = append(prepared.Journal.Attempts, attempt)
			if err := replaceExecutionJournal(journalPath, prepared.Journal); err != nil {
				attemptErr = errors.Join(attemptErr, fmt.Errorf("persist study execution attempt: %w", err))
			}
			return trial, attemptErr
		}}
	}
	orders := make([]string, 0, prepared.Protocol.Preview.SampleSize.Blocks)
	for _, unit := range prepared.Protocol.Preview.Schedule {
		orders = append(orders, unit.Orders[:]...)
	}
	scheduleErr := benchmarkpaired.ExecuteSchedule(orders, arm("baseline", baseline), arm("candidate", candidate))
	baselineSeries, baselineFinishErr := baseline.Finish()
	candidateSeries, candidateFinishErr := candidate.Finish()
	terminalErr := errors.Join(scheduleErr, baselineFinishErr, candidateFinishErr)
	if terminalErr != nil {
		prepared.Journal.TerminalError = terminalErr.Error()
	}
	if err := replaceExecutionJournal(journalPath, prepared.Journal); err != nil {
		return partial, errors.Join(terminalErr, err)
	}
	for _, item := range []struct {
		role   string
		series benchmarkrun.Series
	}{{"baseline", baselineSeries}, {"candidate", candidateSeries}} {
		info, err := os.Lstat(filepath.Join(item.series.ArtifactDir, "result.json"))
		if err != nil || !info.Mode().IsRegular() {
			return fail(errors.Join(terminalErr, fmt.Errorf("%s study series did not finalize", item.role), err))
		}
	}
	afterOptions := options.Qualification
	afterOptions.RecordedAt = options.Now().UTC()
	after, err := options.InspectHost(afterOptions)
	if err != nil {
		return fail(errors.Join(terminalErr, fmt.Errorf("record after study qualification: %w", err)))
	}
	if err := writeRunQualification(prepared.Dir, "after", after); err != nil {
		return fail(errors.Join(terminalErr, err))
	}
	result, err := finalizeRun(root, prepared, before, after, baselineSeries, candidateSeries)
	if err != nil {
		return result, errors.Join(terminalErr, err)
	}
	if result.Status != "completed" {
		return result, errors.Join(terminalErr, fmt.Errorf("study ended with status %s", result.Status))
	}
	return result, terminalErr
}

// Only the active owner's journal is mutable. Finalization binds its last
// complete bytes; an interrupted producer retains its most recent prefix.
func replaceExecutionJournal(path string, journal ExecutionJournal) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("active study journal is not a regular file")
	}
	content, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".study-execution-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if _, err := file.Write(append(content, '\n')); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Chmod(0o644); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func writeRunQualification(dir, name string, artifact benchmarkqualify.Artifact) error {
	path := filepath.Join(dir, "qualification", name+".json")
	if err := benchmarkqualify.WriteFile(path, artifact); err != nil {
		return fmt.Errorf("write %s study qualification: %w", name, err)
	}
	verification, err := benchmarkqualify.VerifyFile(path)
	if err != nil {
		return fmt.Errorf("verify %s study qualification: %w", name, err)
	}
	if !verification.Valid {
		return fmt.Errorf("verify %s study qualification: %s", name, strings.Join(verification.Issues, "; "))
	}
	return nil
}

func withRunDefaults(options Options) Options {
	if options.Runtime == "" {
		options.Runtime = options.SeriesOptions.Runtime
	}
	if options.Runtime == "" {
		options.Runtime = "docker"
	}
	if options.MaxBookendGapSeconds == 0 {
		options.MaxBookendGapSeconds = 4 * 60 * 60
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.RunID == "" {
		options.RunID = "study-" + options.Now().UTC().Format("20060102_150405")
	}
	if options.InspectHost == nil {
		options.InspectHost = benchmarkqualify.Inspect
	}
	if options.StopNativeRuntime == nil {
		options.StopNativeRuntime = stopStudyNativeRuntime
	}
	if options.Stdout == nil {
		options.Stdout = io.Discard
	}
	if options.Stderr == nil {
		options.Stderr = io.Discard
	}
	return options
}

func stopStudyNativeRuntime(root, bindir string, getenv func(string) string, stdout, stderr io.Writer) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	command := exec.Command(filepath.Join(root, "scripts", "runtime.sh"), "down", "single")
	command.Dir = root
	command.Stdout = stdout
	command.Stderr = stderr
	values := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	for _, key := range []string{"POSTGRES_HOST", "POSTGRES_PORT", "POSTGRES_DB", "POSTGRES_USER", "POSTGRES_PASSWORD"} {
		if value := getenv(key); value != "" {
			values[key] = value
		}
	}
	values["PGWORKBENCH_RUNTIME"] = "native"
	values["PGWORKBENCH_NATIVE_BINDIR"] = bindir
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	command.Env = make([]string, 0, len(keys))
	for _, key := range keys {
		command.Env = append(command.Env, key+"="+values[key])
	}
	if err := command.Run(); err != nil {
		return fmt.Errorf("stop native runtime with bound study toolchain %s: %w", bindir, err)
	}
	return nil
}
