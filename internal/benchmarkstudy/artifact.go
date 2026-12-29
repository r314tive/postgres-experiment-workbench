package benchmarkstudy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

func finalizeRun(root string, prepared preparedRun, before, after benchmarkqualify.Artifact, baseline, candidate benchmarkrun.Series) (Result, error) {
	partial := Result{RunID: prepared.Protocol.RunID, ArtifactDir: prepared.Dir}
	refs := []string{}
	for index, s := range []benchmarkrun.Series{baseline, candidate} {
		if s.RunID != armRunID(prepared.Protocol, index) {
			return Result{}, fmt.Errorf("study series identity changed before finalization")
		}
		refs = append(refs, seriesPath(s.RunID))
		for _, trial := range s.Trials {
			refs = append(refs, trial.RunRef)
		}
	}
	if err := copyRoots(root, filepath.Join(prepared.Dir, "evidence"), refs); err != nil {
		return Result{RunID: prepared.Protocol.RunID, ArtifactDir: prepared.Dir}, err
	}
	result, err := reconstructResult(prepared.Dir, prepared.Protocol)
	if err != nil {
		return Result{RunID: prepared.Protocol.RunID, ArtifactDir: prepared.Dir}, err
	}
	if result.StartedAt != before.RecordedAt || result.FinishedAt != after.RecordedAt {
		return partial, fmt.Errorf("qualification changed before study finalization")
	}
	if err := writeJSON(filepath.Join(prepared.Dir, "result.json"), result); err != nil {
		return partial, err
	}
	if err := writeExclusive(filepath.Join(prepared.Dir, "summary.md"), summaryBytes(result)); err != nil {
		return partial, err
	}
	checked, err := Verify(root, prepared.Dir)
	if err != nil || !checked.IsValid() {
		return partial, fmt.Errorf("produced study did not verify: %v; %s", err, strings.Join(checked.Issues, "; "))
	}
	return result, nil
}

func Resolve(root, input string) (string, error) {
	candidates := []string{input}
	if !filepath.IsAbs(input) {
		candidates = append(candidates, filepath.Join(root, input), filepath.Join(root, "runs", "benchmark-study", input))
	}
	for _, candidate := range candidates {
		info, err := os.Lstat(candidate)
		if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			return filepath.Abs(candidate)
		}
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("study directory not found: %s", input)
}

func Verify(root, input string) (VerifyResult, error) {
	dir, err := Resolve(root, input)
	if err != nil {
		return VerifyResult{}, err
	}
	v := VerifyResult{Dir: dir, Issues: []string{}}
	fail := func(err error) (VerifyResult, error) { v.Issues = append(v.Issues, err.Error()); return v, nil }
	// Scan first rejects unsafe modes, links, special files and unbounded trees
	// before any transitive reader traverses this retained evidence.
	initial, err := artifactbundle.Scan(dir, "")
	if err != nil {
		return fail(err)
	}
	if err := checkRootEntries(dir); err != nil {
		return fail(err)
	}
	var protocol Protocol
	if err := readJSON(filepath.Join(dir, "protocol.json"), &protocol); err != nil {
		return fail(err)
	}
	if err := VerifyProtocol(protocol); err != nil {
		return fail(err)
	}
	if filepath.Base(dir) != protocol.RunID {
		return fail(fmt.Errorf("study directory and run identity differ"))
	}
	var recorded Result
	if err := readJSON(filepath.Join(dir, "result.json"), &recorded); err != nil {
		return fail(err)
	}
	recorded.ArtifactDir = dir
	v.Result = &recorded
	expected, err := reconstructResult(dir, protocol)
	if err != nil {
		return fail(err)
	}
	if !reflect.DeepEqual(recorded, expected) {
		return fail(fmt.Errorf("study result does not match independently reconstructed sources, schedule, analysis or terminal state"))
	}
	content, err := strictjson.ReadFile(filepath.Join(dir, "summary.md"), maxStudyJSONBytes)
	if err != nil || !bytes.Equal(content, summaryBytes(expected)) {
		return fail(fmt.Errorf("study summary differs from reconstructed result: %v", err))
	}
	final, err := artifactbundle.Scan(dir, "")
	if err != nil {
		return fail(err)
	}
	if changes := artifactbundle.Compare(initial, final); len(changes) > 0 {
		return fail(fmt.Errorf("study sources changed during verification: %s", strings.Join(changes, "; ")))
	}
	v.Valid = true
	return v, nil
}

func reconstructResult(dir string, p Protocol) (Result, error) {
	inputsRoot, evidenceRoot := filepath.Join(dir, "inputs"), filepath.Join(dir, "evidence")
	inputs, err := artifactbundle.Scan(inputsRoot, "")
	if err != nil {
		return Result{}, err
	}
	if issues := artifactbundle.Compare(p.Inputs, inputs); len(issues) > 0 {
		return Result{}, fmt.Errorf("study input closure mismatch: %s", strings.Join(issues, "; "))
	}
	preview, err := preflight(evidenceRoot, speccatalog.New(inputsRoot), p.Preview.Design.ID, p.Preview.Baseline.Spec, p.Preview.Candidate.Spec, p.SchemaVersion)
	if err != nil || !reflect.DeepEqual(preview, p.Preview) {
		return Result{}, fmt.Errorf("study retained preflight mismatch: %v", err)
	}
	designCheck, err := benchmarkdesign.Verify(evidenceRoot, p.Preview.Design.ID)
	if err != nil || !designCheck.IsValid() || designCheck.Design == nil || designCheck.Design.V2 == nil || designCheck.Design.V2.Analysis != p.Analysis {
		return Result{}, fmt.Errorf("study analysis differs from verified design")
	}
	calibrationProtocol, calibration, calibrationRefs, err := calibrationClosure(evidenceRoot, preview)
	if err != nil {
		return Result{}, err
	}
	if p.Runtime == "native" && (calibrationProtocol.Subject.NativeToolchain == nil || calibrationProtocol.Subject.NativeToolchain.Digest != p.NativeToolchainDigest) {
		return Result{}, fmt.Errorf("study native toolchain differs from retained calibration")
	}
	calibrationRefs = append(calibrationRefs, "runs/benchmark-design/"+preview.Design.ID)
	var before, after benchmarkqualify.Artifact
	for _, item := range []struct {
		name  string
		value *benchmarkqualify.Artifact
	}{{"before", &before}, {"after", &after}} {
		if err := readJSON(filepath.Join(dir, "qualification", item.name+".json"), item.value); err != nil {
			return Result{}, err
		}
		if checked := benchmarkqualify.Verify(*item.value); !checked.Valid {
			return Result{}, fmt.Errorf("invalid %s qualification: %s", item.name, strings.Join(checked.Issues, "; "))
		}
	}
	var journal ExecutionJournal
	if err := readJSON(filepath.Join(dir, "execution.json"), &journal); err != nil {
		return Result{}, err
	}
	series := [2]benchmarkrun.Series{}
	plans := [2]benchmarkplan.Plan{}
	seriesRefs := [2]SeriesRef{}
	roots := append([]string{}, calibrationRefs...)
	for index := range series {
		id := armRunID(p, index)
		ref := seriesPath(id)
		path, err := safeJoin(evidenceRoot, ref)
		if err != nil {
			return Result{}, err
		}
		checked, err := benchmarkartifact.Verify(evidenceRoot, path)
		if err != nil || !checked.IsValid() || checked.Series == nil || checked.Plan == nil {
			return Result{}, fmt.Errorf("invalid study arm %d: %v; %s", index, err, strings.Join(checked.Issues, "; "))
		}
		series[index], plans[index] = *checked.Series, *checked.Plan
		role := []string{"baseline", "candidate"}[index]
		file, err := fileRef(path, "result.json")
		if err != nil {
			return Result{}, err
		}
		seriesRefs[index] = SeriesRef{Role: role, RunID: id, Ref: ref, ResultDigest: file.Digest}
		roots = append(roots, ref)
		for _, trial := range series[index].Trials {
			roots = append(roots, trial.RunRef)
		}
	}
	if err := checkSeriesBindings(p, series, plans, calibration); err != nil {
		return Result{}, err
	}
	if err := checkInputPaths(inputs, plans[:]...); err != nil {
		return Result{}, err
	}
	if err := checkExecutionJournal(p, journal, series); err != nil {
		return Result{}, err
	}
	blocks := DeriveBlocks(p.Preview.Schedule, p.Preview.CalibrationPopulation.Direction, series[0], series[1])
	if err := checkChronology(blocks, series); err != nil {
		return Result{}, err
	}
	var analysis Analysis
	var diagnostics Diagnostics
	version := RunSchemaVersion
	if p.SchemaVersion == legacyProtocolSchemaVersion {
		version = legacyRunSchemaVersion
		analysis, diagnostics = analyzeLegacyBlocks(blocks, p.Preview.SampleSize.Units, p.Analysis.ConfidenceLevel, p.Preview.PracticalRegressionThresholdPct)
	} else {
		analysis, diagnostics = AnalyzeBlocks(blocks, p.Preview.SampleSize.Units, p.Analysis.ConfidenceLevel, p.Preview.PracticalRegressionThresholdPct, p.Preview.CalibrationPopulation.Direction)
	}
	qualification := benchmarkpaired.AssessQualification(benchmarkpaired.QualificationContract{Policy: p.Qualification.Policy, PolicyDigest: p.Qualification.PolicyDigest, StorageLabel: p.Qualification.StorageLabel, ClientPlacement: p.Qualification.ClientPlacement, MaxBookendGapSeconds: p.MaxBookendGapSeconds}, before, after, benchmarkpaired.SeriesArm{Role: "baseline", Series: series[0]}, benchmarkpaired.SeriesArm{Role: "candidate", Series: series[1]})
	settings := benchmarkpaired.AssessEffectiveSettings(benchmarkpaired.EffectiveSettingsContract{ProtocolDigest: p.Digest, Names: p.Preview.EffectiveSettingsNames, TrialsPlanned: p.Preview.SampleSize.TrialsPerArm, CrossArmRule: benchmarkpaired.SettingsRequireDifference}, benchmarkpaired.SeriesArm{Role: "baseline", Series: series[0]}, benchmarkpaired.SeriesArm{Role: "candidate", Series: series[1]})
	status, decision, reasons := terminal(p, journal, series, analysis, qualification, settings)
	if decision == "inconclusive" {
		analysis.Decision = "inconclusive"
	}
	snapshot, err := artifactbundle.Scan(evidenceRoot, "")
	if err != nil {
		return Result{}, err
	}
	if err := checkEvidenceRoots(snapshot, roots); err != nil {
		return Result{}, err
	}
	retainedCalibration := filterSnapshot(snapshot, calibrationRefs)
	if issues := artifactbundle.Compare(p.CalibrationSources, retainedCalibration); len(issues) > 0 {
		return Result{}, fmt.Errorf("calibration changed after protocol reservation: %s", strings.Join(issues, "; "))
	}
	treeDigest, err := artifactbundle.TreeDigest(snapshot)
	if err != nil {
		return Result{}, err
	}
	protocolRef, err := fileRef(dir, "protocol.json")
	if err != nil {
		return Result{}, err
	}
	executionRef, err := fileRef(dir, "execution.json")
	if err != nil {
		return Result{}, err
	}
	beforeRef, err := fileRef(dir, "qualification/before.json")
	if err != nil {
		return Result{}, err
	}
	afterRef, err := fileRef(dir, "qualification/after.json")
	if err != nil {
		return Result{}, err
	}
	r := Result{SchemaVersion: version, RunID: p.RunID, RunDir: ".", Protocol: protocolRef, Execution: executionRef, StartedAt: before.RecordedAt, FinishedAt: after.RecordedAt, Baseline: seriesRefs[0], Candidate: seriesRefs[1], SourceClosure: snapshot, SourceTreeDigest: treeDigest, Blocks: blocks, Analysis: analysis, Diagnostics: diagnostics, Qualification: QualificationResult{Before: beforeRef, After: afterRef, Assessment: qualification}, EffectiveSettings: settings, Status: status, Decision: decision, Reasons: reasons, ArtifactDir: dir}
	r.Digest, err = resultDigest(r)
	return r, err
}

func checkSeriesBindings(p Protocol, series [2]benchmarkrun.Series, plans [2]benchmarkplan.Plan, calibration []benchmarkrun.Series) error {
	seen := map[string]bool{}
	for _, s := range calibration {
		seen[s.RunID] = true
		for _, trial := range s.Trials {
			seen[trial.RunID] = true
		}
	}
	for index, s := range series {
		ref := []SpecRef{p.Preview.Baseline, p.Preview.Candidate}[index]
		if s.RunID != armRunID(p, index) || s.Subject != []string{"baseline", "candidate"}[index] || specRef(plans[index]) != ref || s.Benchmark != ref.Spec || s.SpecDigest != ref.SpecDigest || s.ProtocolDigest != ref.ProtocolDigest || s.ComparisonKeyDigest != ref.ComparisonKeyDigest || s.Runtime != p.Runtime || s.Class != "measurement" || s.Driver != "pgbench" || s.TrialsPlanned != p.Preview.SampleSize.TrialsPerArm || len(s.Trials) > s.TrialsPlanned || s.PrimaryMetric != p.Preview.CalibrationPopulation.PrimaryMetric || s.Direction != p.Preview.CalibrationPopulation.Direction {
			return fmt.Errorf("study arm %d does not match its reserved protocol", index)
		}
		if seen[s.RunID] {
			return fmt.Errorf("study series reuses calibration or another outcome identity")
		}
		seen[s.RunID] = true
		for trialIndex, trial := range s.Trials {
			if trial.Trial != trialIndex+1 || !validTrialIdentity(s.RunID, trialIndex+1, trial.RunID) || seen[trial.RunID] {
				return fmt.Errorf("study trial population reuses or reorders observations")
			}
			seen[trial.RunID] = true
		}
		if s.Environment == nil {
			for _, trial := range s.Trials {
				if trial.Status == "passed" {
					return fmt.Errorf("passing study observation has no runtime fingerprint")
				}
			}
		}
		if s.Environment != nil && (s.Environment.PGConfig != ref.PGConfig || s.Environment.PGConfigDigest != ref.PGConfigDigest || s.Environment.SubjectDimension != "pg_config" || s.Environment.NativeToolchainDigest != p.NativeToolchainDigest) {
			return fmt.Errorf("study runtime configuration/toolchain differs from protocol")
		}
	}
	if series[0].Environment == nil || series[1].Environment == nil {
		return nil // A zero-observation prefix cannot pass the terminal gate.
	}
	left, right := *series[0].Environment, *series[1].Environment
	left.PGConfig, left.PGConfigDigest, left.Digest, left.NativeToolchainManifestRef = "", "", "", ""
	right.PGConfig, right.PGConfigDigest, right.Digest, right.NativeToolchainManifestRef = "", "", "", ""
	if !reflect.DeepEqual(left, right) || series[0].EngineBinaryDigest != series[1].EngineBinaryDigest || series[0].ResetPolicy != series[1].ResetPolicy || !reflect.DeepEqual(series[0].AllowedDifferences, series[1].AllowedDifferences) {
		return fmt.Errorf("study arms differ outside pg_config")
	}
	return nil
}

func checkExecutionJournal(p Protocol, j ExecutionJournal, series [2]benchmarkrun.Series) error {
	if j.SchemaVersion != ExecutionSchemaVersion || j.ProtocolDigest != p.Digest || j.Attempts == nil || len(j.Attempts) > p.Preview.SampleSize.IndividualRuns {
		return fmt.Errorf("invalid study execution journal identity/population")
	}
	counts := [2]int{}
	stopped := false
	for index, attempt := range j.Attempts {
		if attempt.TrialStatus != "" && attempt.TrialStatus != "passed" && attempt.TrialStatus != "failed" && attempt.TrialStatus != "invalid" {
			return fmt.Errorf("study journal has an unsupported trial status")
		}
		block, position := index/2+1, index%2+1
		order := p.Preview.Schedule[(block-1)/2].Orders[(block-1)%2]
		arm := 0
		if order == "AB" && position == 2 || order == "BA" && position == 1 {
			arm = 1
		}
		if stopped || attempt.Sequence != index+1 || attempt.Block != block || attempt.Position != position || attempt.Role != []string{"baseline", "candidate"}[arm] || attempt.Trial != counts[arm]+1 {
			return fmt.Errorf("study journal is not one prefix of the regenerated schedule")
		}
		if attempt.TrialRunID == "" {
			if attempt.Error == "" || index != len(j.Attempts)-1 || attempt.TrialStatus == "passed" {
				return fmt.Errorf("unrecorded trial attempt must terminate with an error")
			}
		} else {
			if counts[arm] >= len(series[arm].Trials) {
				return fmt.Errorf("study journal invents an execution")
			}
			trial := series[arm].Trials[counts[arm]]
			// Final identity revalidation can invalidate an earlier passing
			// trial. Keep the original attempted status in the journal rather
			// than rewriting the execution history after seeing later failures.
			invalidatedLater := (attempt.TrialStatus == "passed" || attempt.TrialStatus == "failed") && trial.Status == "invalid" && j.TerminalError != ""
			if attempt.TrialRunID != trial.RunID || attempt.TrialStatus != trial.Status && !invalidatedLater {
				return fmt.Errorf("study journal does not match retained trial")
			}
			counts[arm]++
		}
		stopped = attempt.Error != "" || attempt.TrialStatus == "failed" || attempt.TrialRunID == ""
	}
	if counts[0] != len(series[0].Trials) || counts[1] != len(series[1].Trials) {
		return fmt.Errorf("study contains unjournaled/replacement executions")
	}
	if stopped && j.TerminalError == "" {
		return fmt.Errorf("study journal discarded terminal execution failure")
	}
	if len(j.Attempts) < p.Preview.SampleSize.IndividualRuns && j.TerminalError == "" {
		return fmt.Errorf("study journal stops early without retaining a failure")
	}
	return nil
}

func checkChronology(blocks []Block, series [2]benchmarkrun.Series) error {
	var previous time.Time
	for _, block := range blocks {
		for _, execution := range block.Executions {
			arm := 0
			if execution.Role == "candidate" {
				arm = 1
			}
			if execution.Trial < 1 || execution.Trial > len(series[arm].Trials) {
				return fmt.Errorf("study block references unavailable execution")
			}
			trial := series[arm].Trials[execution.Trial-1]
			if trial.PhaseTimeline == nil {
				return fmt.Errorf("study execution has no retained phase timeline")
			}
			started, startErr := time.Parse(time.RFC3339Nano, trial.PhaseTimeline.StartedAt)
			finished, finishErr := time.Parse(time.RFC3339Nano, trial.PhaseTimeline.FinishedAt)
			if startErr != nil || finishErr != nil || finished.Before(started) || !previous.IsZero() && started.Before(previous) {
				return fmt.Errorf("study execution chronology violates regenerated schedule")
			}
			previous = finished
		}
	}
	return nil
}

func terminal(p Protocol, j ExecutionJournal, series [2]benchmarkrun.Series, a Analysis, q benchmarkqualify.BookendAssessment, s benchmarkpaired.EffectiveSettingsAssessment) (string, string, []string) {
	reasons := []string{}
	status := "completed"
	for _, arm := range series {
		if len(arm.Trials) != p.Preview.SampleSize.TrialsPerArm || arm.TrialsValid != p.Preview.SampleSize.TrialsPerArm {
			status = "incomplete"
			reasons = append(reasons, "every planned study trial must be valid; no replacement or extension")
		}
		if arm.Status != "passed" {
			reasons = append(reasons, "study arm ended with status "+arm.Status)
			if status == "completed" {
				status = "invalid"
			}
		}
	}
	if j.TerminalError != "" {
		reasons = append(reasons, "execution journal records a terminal failure")
		if status == "completed" {
			status = "invalid"
		}
	}
	if q.Status != benchmarkqualify.BookendStatusRecordedPolicyPassed {
		reasons = append(reasons, q.Reasons...)
		if status == "completed" {
			status = "invalid"
		}
	}
	if s.Status != "verified-different" {
		reasons = append(reasons, s.Reasons...)
		if status == "completed" {
			status = "invalid"
		}
	}
	if a.Status != "complete" {
		reasons = append(reasons, a.Reasons...)
		if status == "completed" {
			status = "invalid"
		}
	}
	sort.Strings(reasons)
	unique := []string{}
	for _, reason := range reasons {
		if len(unique) == 0 || unique[len(unique)-1] != reason {
			unique = append(unique, reason)
		}
	}
	if status != "completed" {
		return status, "inconclusive", unique
	}
	return status, a.Decision, unique
}

func checkRootEntries(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	want := map[string]bool{"protocol.json": true, "execution.json": true, "result.json": true, "summary.md": true, "inputs": true, "evidence": true, "qualification": true}
	if len(entries) != len(want) {
		return fmt.Errorf("study artifact root contains missing or unexpected entries")
	}
	for _, entry := range entries {
		if !want[entry.Name()] {
			return fmt.Errorf("unexpected study root entry")
		}
	}
	entries, err = os.ReadDir(filepath.Join(dir, "qualification"))
	if err != nil {
		return err
	}
	if len(entries) != 2 || entries[0].Name() != "after.json" || entries[1].Name() != "before.json" {
		return fmt.Errorf("unexpected qualification closure")
	}
	return nil
}

func checkInputPaths(snapshot artifactbundle.Snapshot, plans ...benchmarkplan.Plan) error {
	paths := map[string]bool{}
	for _, p := range plans {
		for _, path := range []string{"benchmarks/" + p.Spec + ".env", "experiments/" + p.ExperimentSpec + ".env", "workloads/" + p.WorkloadSpec + ".env", "configs/" + p.PGConfig + "/postgresql.conf", "topologies/" + p.TargetTopology + ".env", p.WorkloadScript} {
			if path != "" {
				paths[path] = true
			}
		}
	}
	if len(paths) != len(snapshot.Files) {
		return fmt.Errorf("study input closure includes unbound sources")
	}
	for _, file := range snapshot.Files {
		if !paths[file.Path] {
			return fmt.Errorf("study input closure path is not declared")
		}
	}
	dirs := map[string]bool{}
	for path := range paths {
		for parent := filepath.ToSlash(filepath.Dir(path)); parent != "."; parent = filepath.ToSlash(filepath.Dir(parent)) {
			dirs[parent] = true
		}
	}
	if len(dirs) != len(snapshot.Directories) {
		return fmt.Errorf("study input directory closure is not exact")
	}
	for _, dir := range snapshot.Directories {
		if !dirs[dir.Path] {
			return fmt.Errorf("study input has an undeclared directory")
		}
	}
	return nil
}

func checkEvidenceRoots(snapshot artifactbundle.Snapshot, roots []string) error {
	if !reflect.DeepEqual(snapshot, filterSnapshot(snapshot, roots)) {
		return fmt.Errorf("study evidence contains sources outside its transitive closure")
	}
	return nil
}

func filterSnapshot(snapshot artifactbundle.Snapshot, roots []string) artifactbundle.Snapshot {
	selected := artifactbundle.Snapshot{Files: []artifactbundle.File{}, Directories: []artifactbundle.Directory{}}
	inside := func(path string, directory bool) bool {
		for _, root := range roots {
			if path == root || strings.HasPrefix(path, root+"/") || directory && strings.HasPrefix(root, path+"/") {
				return true
			}
		}
		return false
	}
	for _, file := range snapshot.Files {
		if inside(file.Path, false) {
			selected.Files = append(selected.Files, file)
		}
	}
	for _, dir := range snapshot.Directories {
		if inside(dir.Path, true) {
			selected.Directories = append(selected.Directories, dir)
		}
	}
	return selected
}

func armRunID(p Protocol, index int) string { return p.RunID + []string{"-a", "-b"}[index] }
func seriesPath(id string) string           { return "runs/benchmarks/" + id }

func validTrialIdentity(seriesID string, number int, runID string) bool {
	return number >= 1 && number <= 100 && benchmarkrun.ValidRunID(runID) && runID == fmt.Sprintf("%s-t%03d", seriesID, number)
}

func resultDigest(r Result) (string, error) {
	r.Digest = ""
	content, err := json.Marshal(r)
	return evidence.DigestBytes(content), err
}

func summaryBytes(r Result) []byte {
	model := "design-v3 log-ratio"
	if r.SchemaVersion == legacyRunSchemaVersion {
		model = "design-v2"
	}
	return []byte(fmt.Sprintf("# Benchmark study\n\nRun: %s\nStatus: %s\nDecision: %s\nAnalysis: %s\nScope: conditional on the acknowledged %s model\nComplete units: %d / %d\n\nOrder, drift and missingness diagnostics are descriptive, not assumption tests.\nVerification binds local recorded evidence; it is not remote host attestation, achieved power or Linux acceptance.\n", r.RunID, r.Status, r.Decision, r.Analysis.Method, model, r.Analysis.CompleteUnits, r.Analysis.ExpectedUnits))
}

func RenderResult(w io.Writer, r Result) error { _, err := w.Write(summaryBytes(r)); return err }
func RenderResultJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
