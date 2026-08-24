package benchmarkaa

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarksettings"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const maxAAJSONBytes = 16 << 20

const (
	aaArtifactFileMode      = os.FileMode(0o644)
	aaArtifactDirectoryMode = os.FileMode(0o755)
)

func Resolve(root, input string) (string, error) {
	candidates := []string{input}
	if !filepath.IsAbs(input) {
		candidates = append(candidates, filepath.Join(root, input), filepath.Join(root, "runs", "benchmark-aa", input))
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
	return "", fmt.Errorf("A/A benchmark directory not found: %s", input)
}

func Load(root, input string) (Result, error) {
	dir, err := Resolve(root, input)
	if err != nil {
		return Result{}, err
	}
	var result Result
	if err := strictjson.LoadFileRequired(filepath.Join(dir, "result.json"), maxAAJSONBytes, &result); err != nil {
		return Result{}, err
	}
	result.ArtifactDir = dir
	return result, nil
}

func Verify(root, input string) (VerifyResult, error) {
	dir, err := Resolve(root, input)
	if err != nil {
		return VerifyResult{}, err
	}
	verification := VerifyResult{Dir: dir, Issues: []string{}}
	checkArtifactFilesystem(&verification, dir)
	checkDirectory(&verification, dir, "A/A artifact root")
	for _, name := range []string{"protocol.json", "result.json", "blocks.tsv", "summary.md"} {
		checkRegular(&verification, filepath.Join(dir, name), name)
	}
	for _, item := range []struct{ path, label string }{
		{filepath.Join(dir, "qualification"), "qualification"},
		{filepath.Join(dir, "blocks"), "blocks"},
	} {
		checkDirectory(&verification, item.path, item.label)
	}

	var protocol Protocol
	protocolValid := false
	protocolLoaded := false
	if err := strictjson.LoadFileRequired(filepath.Join(dir, "protocol.json"), maxAAJSONBytes, &protocol); err != nil {
		addIssue(&verification, "protocol.json parse failed: %v", err)
	} else {
		protocolLoaded = true
		if err := VerifyProtocol(protocol); err != nil {
			addIssue(&verification, "protocol verification failed: %v", err)
		} else {
			protocolValid = true
		}
	}
	checkArtifactClosure(&verification, dir, protocolLoaded && protocol.Runtime == "native")
	if protocolValid {
		checkNativeToolchainSnapshot(&verification, dir, protocol)
	}
	result, loadErr := Load(root, dir)
	if loadErr != nil {
		addIssue(&verification, "result.json parse failed: %v", loadErr)
		verification.Valid = false
		return verification, nil
	}
	verification.Result = &result
	checkResultIdentity(&verification, dir, protocol, result)
	checkFileRef(&verification, dir, result.ProtocolRef, "protocol.json", "protocol")
	checkFileRef(&verification, dir, result.Qualification.Before, "qualification/before.json", "before qualification")
	checkFileRef(&verification, dir, result.Qualification.After, "qualification/after.json", "after qualification")

	before, beforeOK := loadQualification(&verification, filepath.Join(dir, "qualification", "before.json"), "before")
	after, afterOK := loadQualification(&verification, filepath.Join(dir, "qualification", "after.json"), "after")
	if protocolValid {
		artifactRoot := inferArtifactRoot(root, dir)
		armA, armAPlan, armAOK := loadSeries(&verification, artifactRoot, result.ArmA, protocol.ArmA)
		armB, armBPlan, armBOK := loadSeries(&verification, artifactRoot, result.ArmB, protocol.ArmB)
		if armA.RunID == "" || armB.RunID == "" {
			addIssue(&verification, "A/A transitive source closure cannot be independently reconstructed without both arm series")
		} else if actualClosure, closureErr := buildSourceClosure(artifactRoot, result.ArmA, result.ArmB, armA, armB); closureErr != nil {
			addIssue(&verification, "scan A/A transitive source closure: %v", closureErr)
		} else {
			for _, issue := range compareSourceClosures(result.SourceClosure, actualClosure) {
				addIssue(&verification, "A/A transitive %s", issue)
			}
		}
		if armAOK && armBOK {
			checkSeriesProtocol(&verification, protocol, armA, armB, armAPlan, armBPlan)
			derivedBlocks := DeriveBlocks(protocol, armA, armB)
			if !reflect.DeepEqual(derivedBlocks, result.Blocks) {
				addIssue(&verification, "blocks do not match independently reconstructed A/A series trials")
			}
			checkScheduleChronology(&verification, derivedBlocks, armA, armB)
			checkBlockFiles(&verification, dir, derivedBlocks)
			checkBytes(&verification, filepath.Join(dir, "blocks.tsv"), blocksTSVBytes(derivedBlocks), "blocks.tsv")
			diagnostics := deriveDiagnostics(protocol, derivedBlocks)
			if !reflect.DeepEqual(diagnostics, result.Diagnostics) {
				addIssue(&verification, "A/A diagnostics do not match independent recomputation")
			}
			if beforeOK && afterOK {
				qualification := benchmarkpaired.AssessQualification(benchmarkpaired.QualificationContract{
					Policy: protocol.Qualification.Policy, PolicyDigest: protocol.Qualification.PolicyDigest,
					StorageLabel: protocol.Qualification.StorageLabel, ClientPlacement: protocol.Qualification.ClientPlacement,
					MaxBookendGapSeconds: protocol.MaxBookendGapSeconds,
				}, before, after, benchmarkpaired.SeriesArm{Role: RoleArmA, Series: armA}, benchmarkpaired.SeriesArm{Role: RoleArmB, Series: armB})
				if !reflect.DeepEqual(qualification, result.Qualification.Assessment) {
					addIssue(&verification, "A/A qualification assessment does not match independent recomputation")
				}
				settings := assessEffectiveSettings(protocol, armA, armB)
				if !reflect.DeepEqual(settings, result.EffectiveSettings) {
					addIssue(&verification, "A/A effective pg_settings assessment does not match independent recomputation")
				}
				status, reasons := deriveTerminal(protocol, armA, armB, derivedBlocks, qualification, settings, diagnostics)
				if result.Status != status || result.Conclusion != DiagnosticConclusion || !reflect.DeepEqual(result.Reasons, reasons) {
					addIssue(&verification, "A/A terminal status, conclusion, or reasons do not match independent derivation")
				}
				if result.StartedAt != before.RecordedAt || result.FinishedAt != after.RecordedAt {
					addIssue(&verification, "A/A interval does not match qualification bookends")
				}
			}
		}
	}
	checkBytes(&verification, filepath.Join(dir, "summary.md"), summaryBytes(result), "summary.md")
	if digest, err := resultDigest(result); err != nil {
		addIssue(&verification, "A/A result digest cannot be recomputed: %v", err)
	} else if digest != result.Digest {
		addIssue(&verification, "A/A result digest mismatch")
	}
	verification.Valid = verification.IsValid()
	return verification, nil
}

func checkNativeToolchainSnapshot(verification *VerifyResult, dir string, protocol Protocol) {
	toolchainDir := filepath.Join(dir, "toolchain")
	if protocol.Runtime != "native" {
		if _, err := os.Lstat(toolchainDir); !os.IsNotExist(err) {
			addIssue(verification, "Docker A/A protocol contains an unexpected native toolchain snapshot")
		}
		return
	}
	if protocol.Subject.NativeToolchain == nil {
		addIssue(verification, "native A/A protocol has no toolchain identity")
		return
	}
	wantRef := filepath.ToSlash(filepath.Join("toolchain", nativetoolchain.ManifestName))
	if protocol.Subject.NativeToolchain.ManifestRef != wantRef {
		addIssue(verification, "native A/A toolchain manifest reference is invalid")
		return
	}
	manifest, err := nativetoolchain.VerifySnapshotBounded(toolchainDir, protocol.Subject.NativeToolchain.Digest)
	if err != nil {
		addIssue(verification, "native A/A toolchain snapshot is invalid: %v", err)
		return
	}
	identity := protocol.Subject.NativeToolchain
	if manifest.SourceCommit != identity.SourceCommit || manifest.BuildProvenance != identity.BuildProvenance || nativetoolchain.Version(manifest, "postgres") != identity.PostgresVersion || nativetoolchain.Version(manifest, "pgbench") != identity.PgbenchVersion || nativetoolchain.Version(manifest, "psql") != identity.PsqlVersion {
		addIssue(verification, "native A/A toolchain snapshot differs from protocol identity")
	}
}

func checkResultIdentity(verification *VerifyResult, dir string, protocol Protocol, result Result) {
	if result.SchemaVersion != RunSchemaVersion || result.ArtifactType != RunArtifactType || result.SchedulerVersion != SchedulerVersion {
		addIssue(verification, "unsupported A/A result schema, artifact type, or scheduler")
	}
	if result.RunID == "" || result.RunID != protocol.RunID || filepath.Base(dir) != result.RunID || !benchmarkrun.ValidRunID(result.RunID) {
		addIssue(verification, "A/A result run identity mismatch")
	}
	if result.RunDir != "." {
		addIssue(verification, "A/A result run_dir must be portable '.'")
	}
	if !canonicalUTC(result.StartedAt) || !canonicalUTC(result.FinishedAt) {
		addIssue(verification, "A/A timestamps must be canonical UTC RFC3339Nano")
	} else {
		started, _ := time.Parse(time.RFC3339Nano, result.StartedAt)
		finished, _ := time.Parse(time.RFC3339Nano, result.FinishedAt)
		if finished.Before(started) {
			addIssue(verification, "A/A result finishes before it starts")
		}
	}
	if !evidence.IsDigest(result.Digest) {
		addIssue(verification, "A/A result digest is invalid")
	}
	if result.Status != "completed" && result.Status != "incomplete" && result.Status != "invalid" {
		addIssue(verification, "A/A result status is invalid")
	}
	if result.Conclusion != DiagnosticConclusion {
		addIssue(verification, "A/A conclusion must remain diagnostic-only")
	}
	if result.Blocks == nil || result.Reasons == nil || result.Diagnostics.Reasons == nil || result.EffectiveSettings.Names == nil || result.EffectiveSettings.EffectiveDifferences == nil || result.EffectiveSettings.Reasons == nil {
		addIssue(verification, "A/A required arrays must be present")
	}
	for _, issue := range validateSourceClosure(result.SourceClosure) {
		addIssue(verification, "A/A transitive %s", issue)
	}
	if result.Diagnostics.Status != "complete" && result.Diagnostics.Status != "partial" && result.Diagnostics.Status != "unavailable" {
		addIssue(verification, "A/A diagnostics status is invalid")
	}
	if result.Diagnostics.AlgorithmVersion != protocol.Analysis.AlgorithmVersion || result.Diagnostics.DispersionMethod != protocol.Analysis.DispersionMethod || result.Diagnostics.OrderEffectMethod != protocol.Analysis.OrderEffectMethod || result.Diagnostics.TimeTrendMethod != protocol.Analysis.TimeTrendMethod {
		addIssue(verification, "A/A diagnostic algorithm identity differs from protocol")
	}
	if !reflect.DeepEqual(result.EffectiveSettings.Names, protocol.EffectiveSettings.Names) {
		addIssue(verification, "A/A effective pg_settings names differ from protocol")
	}
	if !reflect.DeepEqual(result.Reasons, uniqueSorted(result.Reasons)) || !reflect.DeepEqual(result.Diagnostics.Reasons, uniqueSorted(result.Diagnostics.Reasons)) {
		addIssue(verification, "A/A reasons are not sorted and unique")
	}
}

func loadQualification(verification *VerifyResult, path, label string) (benchmarkqualify.Artifact, bool) {
	content, err := strictjson.ReadFile(path, maxAAJSONBytes)
	if err != nil {
		addIssue(verification, "%s A/A qualification read failed: %v", label, err)
		return benchmarkqualify.Artifact{}, false
	}
	var artifact benchmarkqualify.Artifact
	if err := strictjson.ParseRequired(content, &artifact); err != nil {
		addIssue(verification, "%s A/A qualification parse failed: %v", label, err)
		return benchmarkqualify.Artifact{}, false
	}
	checked := benchmarkqualify.Verify(artifact)
	for _, issue := range checked.Issues {
		addIssue(verification, "%s A/A qualification invalid: %s", label, issue)
	}
	return artifact, checked.Valid
}

func loadSeries(verification *VerifyResult, artifactRoot string, reference SeriesRef, want ArmProtocol) (benchmarkrun.Series, benchmarkplan.Plan, bool) {
	if reference.Role != want.Role || reference.Label != want.Label || reference.RunID != want.SeriesRunID || !benchmarkrun.ValidRunID(reference.RunID) {
		addIssue(verification, "%s series reference identity is invalid", want.Role)
		return benchmarkrun.Series{}, benchmarkplan.Plan{}, false
	}
	wantRef := filepath.ToSlash(filepath.Join("runs", "benchmarks", reference.RunID))
	if reference.Ref != wantRef || !evidence.IsPortablePath(reference.Ref) {
		addIssue(verification, "%s series reference path is not canonical", want.Role)
		return benchmarkrun.Series{}, benchmarkplan.Plan{}, false
	}
	path, err := safeExistingJoin(artifactRoot, reference.Ref)
	if err != nil {
		addIssue(verification, "%s series reference is unsafe: %v", want.Role, err)
		return benchmarkrun.Series{}, benchmarkplan.Plan{}, false
	}
	checked, err := benchmarkartifact.Verify(artifactRoot, path)
	if err != nil {
		addIssue(verification, "%s series verification failed: %v", want.Role, err)
		return benchmarkrun.Series{}, benchmarkplan.Plan{}, false
	}
	for _, issue := range checked.Issues {
		addIssue(verification, "%s series invalid: %s", want.Role, issue)
	}
	if checked.Series == nil || checked.Plan == nil {
		addIssue(verification, "%s series or plan is missing", want.Role)
		return benchmarkrun.Series{}, benchmarkplan.Plan{}, false
	}
	digest, digestErr := evidence.DigestFile(filepath.Join(path, "result.json"))
	if digestErr != nil || digest != reference.ResultDigest {
		addIssue(verification, "%s series result digest mismatch", want.Role)
	}
	if checked.Series.RunID != reference.RunID {
		addIssue(verification, "%s series run id mismatch", want.Role)
	}
	return *checked.Series, *checked.Plan, checked.IsValid() && digestErr == nil && digest == reference.ResultDigest
}

func checkSeriesProtocol(verification *VerifyResult, protocol Protocol, armA, armB benchmarkrun.Series, armAPlan, armBPlan benchmarkplan.Plan) {
	if !reflect.DeepEqual(armAPlan, armBPlan) {
		addIssue(verification, "A/A arms do not retain one identical benchmark plan")
	}
	if armA.SchemaVersion != armB.SchemaVersion {
		addIssue(verification, "A/A arm series schema versions differ")
	}
	for _, item := range []struct {
		arm    ArmProtocol
		series benchmarkrun.Series
		plan   benchmarkplan.Plan
	}{{protocol.ArmA, armA, armAPlan}, {protocol.ArmB, armB, armBPlan}} {
		series := item.series
		if series.Benchmark != protocol.Subject.Benchmark || series.Subject != item.arm.Label || series.ProtocolDigest != protocol.Subject.ProtocolDigest {
			addIssue(verification, "%s series does not match A/A subject identity", item.arm.Role)
		}
		if series.Runtime != protocol.Runtime || series.Class != "measurement" || series.PrimaryMetric != protocol.PrimaryMetric || series.Direction != protocol.Direction || series.ComparisonKeyDigest != protocol.ComparisonKeyDigest || series.TrialsPlanned != protocol.BlocksPlanned {
			addIssue(verification, "%s series does not match A/A comparison identity", item.arm.Role)
		}
		if series.Environment == nil || series.Environment.PGConfig != protocol.Subject.PGConfig || series.Environment.PGConfigDigest != protocol.Subject.PGConfigDigest {
			addIssue(verification, "%s series PostgreSQL configuration differs from A/A protocol", item.arm.Role)
		} else {
			environment := series.Environment
			if environment.SubjectDimension != "pg_config" {
				addIssue(verification, "%s series subject dimension is not pg_config", item.arm.Role)
			}
			if protocol.Runtime == "native" {
				expectedRef := filepath.ToSlash(filepath.Join("runs", "benchmarks", series.RunID, benchmarkrun.NativeToolchainSeriesRef))
				if protocol.Subject.NativeToolchain == nil || environment.NativeToolchainDigest != protocol.Subject.NativeToolchain.Digest || environment.NativeToolchainManifestRef != expectedRef || environment.NativeToolchainProvenance != nativetoolchain.Unattested {
					addIssue(verification, "%s native series toolchain identity differs from A/A protocol", item.arm.Role)
				}
			}
		}
		if item.plan.ClientPlacement != protocol.Qualification.ClientPlacement {
			addIssue(verification, "%s plan client placement differs from A/A qualification", item.arm.Role)
		}
	}
	if armA.RunID == armB.RunID || populationsOverlap(armA, armB) {
		addIssue(verification, "A/A arm series populations are not distinct")
	}
	if armA.ResetPolicy != armB.ResetPolicy || armA.EngineBinaryDigest != armB.EngineBinaryDigest || !reflect.DeepEqual(armA.AllowedDifferences, armB.AllowedDifferences) {
		addIssue(verification, "A/A arm execution protocols differ")
	}
	if armA.Environment != nil && armB.Environment != nil {
		left, right := *armA.Environment, *armB.Environment
		left.Digest, right.Digest = "", ""
		left.NativeToolchainManifestRef, right.NativeToolchainManifestRef = "", ""
		if !reflect.DeepEqual(left, right) {
			addIssue(verification, "A/A arm runtime fingerprints differ")
		}
	}
	names, err := benchmarksettings.UnionConfigSettingNames(filepath.Join(armA.ArtifactDir, "protocol", "postgresql.conf"), filepath.Join(armB.ArtifactDir, "protocol", "postgresql.conf"))
	if err != nil {
		addIssue(verification, "A/A effective pg_settings protocol cannot be re-derived: %v", err)
	} else if !reflect.DeepEqual(names, protocol.EffectiveSettings.Names) {
		addIssue(verification, "A/A effective pg_settings names differ from series snapshots")
	}
}

func checkScheduleChronology(verification *VerifyResult, blocks []Block, armA, armB benchmarkrun.Series) {
	trials := map[string][]benchmarkrun.Trial{RoleArmA: armA.Trials, RoleArmB: armB.Trials}
	var previous time.Time
	for _, block := range blocks {
		for _, execution := range block.Executions {
			if execution.Trial <= 0 || execution.Trial > len(trials[execution.Role]) {
				addIssue(verification, "A/A block %d references a missing trial", block.Number)
				continue
			}
			trial := trials[execution.Role][execution.Trial-1]
			if trial.PhaseTimeline == nil {
				addIssue(verification, "A/A block %d execution has no phase timeline", block.Number)
				continue
			}
			started, startErr := time.Parse(time.RFC3339Nano, trial.PhaseTimeline.StartedAt)
			finished, finishErr := time.Parse(time.RFC3339Nano, trial.PhaseTimeline.FinishedAt)
			if startErr != nil || finishErr != nil {
				addIssue(verification, "A/A block %d execution phase interval is invalid", block.Number)
				continue
			}
			if !previous.IsZero() && started.Before(previous) {
				addIssue(verification, "A/A block %d overlaps or precedes the declared schedule", block.Number)
			}
			previous = finished
		}
	}
}

func checkBlockFiles(verification *VerifyResult, dir string, blocks []Block) {
	blockDir := filepath.Join(dir, "blocks")
	entries, err := readDirectoryEntriesBounded(blockDir, maxAAPlannedBlocks)
	if err != nil {
		addIssue(verification, "A/A blocks directory cannot be read: %v", err)
		return
	}
	if len(entries) != len(blocks) {
		addIssue(verification, "A/A blocks directory has %d entries, want %d", len(entries), len(blocks))
	}
	for _, block := range blocks {
		name := fmt.Sprintf("%03d-%s.json", block.Number, strings.ToLower(block.PlannedOrder))
		var stored Block
		if err := strictjson.LoadFileRequired(filepath.Join(blockDir, name), maxAAJSONBytes, &stored); err != nil {
			addIssue(verification, "%s parse failed: %v", name, err)
		} else if !reflect.DeepEqual(stored, block) {
			addIssue(verification, "%s does not match independently reconstructed A/A block", name)
		}
	}
	for _, entry := range entries {
		info, infoErr := os.Lstat(filepath.Join(blockDir, entry.Name()))
		if infoErr != nil || info.Mode() != aaArtifactFileMode || fileHasMultipleLinks(info) {
			addIssue(verification, "A/A blocks directory contains an unsafe entry: %s", entry.Name())
		}
	}
}

func checkFileRef(verification *VerifyResult, base string, reference FileRef, wantPath, label string) {
	if reference.Path != wantPath || !evidence.IsPortablePath(reference.Path) || !evidence.IsDigest(reference.Digest) || reference.Size <= 0 {
		addIssue(verification, "A/A %s file reference is invalid", label)
		return
	}
	path, err := safeExistingJoin(base, reference.Path)
	if err != nil {
		addIssue(verification, "A/A %s file reference is unsafe: %v", label, err)
		return
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != aaArtifactFileMode || fileHasMultipleLinks(info) || info.Size() != reference.Size {
		addIssue(verification, "A/A %s file reference size or type mismatch", label)
		return
	}
	digest, err := evidence.DigestFile(path)
	if err != nil || digest != reference.Digest {
		addIssue(verification, "A/A %s file reference digest mismatch", label)
	}
}

func populationsOverlap(left, right benchmarkrun.Series) bool {
	seen := make(map[string]struct{}, len(left.Trials))
	for _, trial := range left.Trials {
		seen[trial.RunID] = struct{}{}
	}
	for _, trial := range right.Trials {
		if _, ok := seen[trial.RunID]; ok {
			return true
		}
	}
	return false
}

func checkBytes(verification *VerifyResult, path string, want []byte, label string) {
	got, err := strictjson.ReadFile(path, maxAAJSONBytes)
	if err != nil {
		// summary.md and blocks.tsv are not JSON, so use the generic bounded reader.
		got, err = readRegularLimited(path, maxAAJSONBytes)
	}
	if err != nil {
		addIssue(verification, "%s read failed: %v", label, err)
		return
	}
	if !bytes.Equal(got, want) {
		addIssue(verification, "%s does not match independently rendered content", label)
	}
}

func readRegularLimited(path string, maximum int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode() != aaArtifactFileMode || fileHasMultipleLinks(info) || info.Size() > maximum {
		return nil, fmt.Errorf("file is not a bounded regular non-hardlinked 0644 file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maximum+1))
	if err != nil || int64(len(content)) > maximum {
		return nil, fmt.Errorf("file exceeds maximum size")
	}
	return content, nil
}

func safeExistingJoin(base, reference string) (string, error) {
	if !evidence.IsPortablePath(reference) {
		return "", fmt.Errorf("reference is not portable")
	}
	base, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", fmt.Errorf("resolve artifact root: %w", err)
	}
	path := filepath.Join(base, filepath.FromSlash(reference))
	relative, err := filepath.Rel(base, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("reference escapes artifact root")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	resolvedRelative, err := filepath.Rel(base, resolved)
	if err != nil || resolvedRelative == ".." || strings.HasPrefix(resolvedRelative, ".."+string(filepath.Separator)) || filepath.Clean(resolved) != filepath.Clean(path) {
		return "", fmt.Errorf("reference traverses a symlink or escapes artifact root")
	}
	return path, nil
}

func inferArtifactRoot(root, dir string) string {
	clean := filepath.Clean(dir)
	if filepath.Base(filepath.Dir(clean)) == "benchmark-aa" && filepath.Base(filepath.Dir(filepath.Dir(clean))) == "runs" {
		return filepath.Dir(filepath.Dir(filepath.Dir(clean)))
	}
	absolute, err := filepath.Abs(root)
	if err == nil {
		return absolute
	}
	return root
}

func checkRegular(verification *VerifyResult, path, label string) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != aaArtifactFileMode || fileHasMultipleLinks(info) || info.Size() == 0 {
		addIssue(verification, "%s is not a non-empty regular non-hardlinked 0644 file", label)
	}
}

func checkArtifactFilesystem(verification *VerifyResult, root string) {
	for _, check := range []struct {
		directory string
		label     string
		maximum   int
	}{
		{root, "A/A artifact root", 7},
		{filepath.Join(root, "qualification"), "A/A qualification", 2},
		{filepath.Join(root, "blocks"), "A/A blocks", maxAAPlannedBlocks},
	} {
		entries, err := readDirectoryEntriesBounded(check.directory, check.maximum)
		if err != nil {
			addIssue(verification, "%s filesystem scan failed: %v", check.label, err)
			continue
		}
		for _, entry := range entries {
			info, err := os.Lstat(filepath.Join(check.directory, entry.Name()))
			if err != nil {
				addIssue(verification, "%s entry cannot be inspected: %s", check.label, entry.Name())
				continue
			}
			if info.IsDir() {
				if info.Mode() != os.ModeDir|aaArtifactDirectoryMode {
					addIssue(verification, "A/A artifact directory mode is not 0755: %s", entry.Name())
				}
				continue
			}
			if info.Mode() != aaArtifactFileMode || fileHasMultipleLinks(info) {
				addIssue(verification, "A/A artifact entry is not a regular non-hardlinked 0644 file: %s", entry.Name())
			}
		}
	}
}

func checkArtifactClosure(verification *VerifyResult, root string, native bool) {
	rootEntries := map[string]bool{
		"protocol.json": false,
		"result.json":   false,
		"blocks.tsv":    false,
		"summary.md":    false,
		"qualification": true,
		"blocks":        true,
	}
	if native {
		rootEntries["toolchain"] = true
	}
	checkClosedDirectory(verification, root, "A/A artifact root", rootEntries)
	checkClosedDirectory(verification, filepath.Join(root, "qualification"), "A/A qualification", map[string]bool{
		"before.json": false,
		"after.json":  false,
	})
}

func checkClosedDirectory(verification *VerifyResult, directory, label string, expected map[string]bool) {
	entries, err := readDirectoryEntriesBounded(directory, len(expected))
	if err != nil {
		if strings.Contains(err.Error(), "entry limit exceeded") {
			addIssue(verification, "%s contains unexpected entry population: %v", label, err)
		} else {
			addIssue(verification, "%s directory cannot be read: %v", label, err)
		}
		return
	}
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		wantDirectory, exists := expected[entry.Name()]
		if !exists {
			addIssue(verification, "%s contains unexpected entry: %s", label, entry.Name())
			continue
		}
		seen[entry.Name()] = struct{}{}
		info, infoErr := os.Lstat(filepath.Join(directory, entry.Name()))
		if infoErr != nil || wantDirectory && info.Mode() != os.ModeDir|aaArtifactDirectoryMode || !wantDirectory && (info.Mode() != aaArtifactFileMode || fileHasMultipleLinks(info)) {
			addIssue(verification, "%s entry has unexpected type or mode: %s", label, entry.Name())
		}
	}
	for name := range expected {
		if _, exists := seen[name]; !exists {
			addIssue(verification, "%s is missing required entry: %s", label, name)
		}
	}
}

// readDirectoryEntriesBounded reads fixed batches from a pinned directory
// descriptor and refuses the first entry beyond the caller's closed shape.
// This keeps malformed artifacts from forcing an unbounded os.ReadDir slice.
func readDirectoryEntriesBounded(directory string, maximum int) ([]os.DirEntry, error) {
	if maximum < 0 {
		return nil, fmt.Errorf("invalid directory entry limit")
	}
	before, err := os.Lstat(directory)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("path is not a real directory")
	}
	handle, err := openAASourceNoFollow(directory)
	if err != nil {
		return nil, err
	}
	opened, err := handle.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(before, opened) {
		_ = handle.Close()
		return nil, fmt.Errorf("directory changed identity before reading")
	}
	entries := make([]os.DirEntry, 0, maximum)
	for {
		batch, readErr := handle.ReadDir(64)
		if len(entries)+len(batch) > maximum {
			_ = handle.Close()
			return nil, fmt.Errorf("directory entry limit exceeded: maximum %d", maximum)
		}
		entries = append(entries, batch...)
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = handle.Close()
			return nil, readErr
		}
	}
	after, statErr := handle.Stat()
	closeErr := handle.Close()
	if statErr != nil {
		return nil, statErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if !after.IsDir() || !os.SameFile(opened, after) || after.Mode() != opened.Mode() {
		return nil, fmt.Errorf("directory changed while reading")
	}
	return entries, nil
}

func checkDirectory(verification *VerifyResult, path, label string) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != os.ModeDir|aaArtifactDirectoryMode {
		addIssue(verification, "%s is not a real 0755 directory", label)
	}
}

func addIssue(verification *VerifyResult, format string, args ...any) {
	verification.Issues = append(verification.Issues, fmt.Sprintf(format, args...))
	verification.Issues = uniqueSorted(verification.Issues)
}

func canonicalUTC(value string) bool {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	return err == nil && parsed.Location() == time.UTC && parsed.Format(time.RFC3339Nano) == value
}

func Render(w io.Writer, result Result) error {
	_, err := fmt.Fprintf(w, "A/A run: %s\nStatus: %s\nConclusion: %s\nDiagnostics: %s\nArtifact: %s\n", result.RunID, result.Status, result.Conclusion, result.Diagnostics.Status, result.ArtifactDir)
	return err
}

func RenderVerify(w io.Writer, result VerifyResult) error {
	if result.IsValid() {
		status := "unknown"
		if result.Result != nil {
			status = result.Result.Status
		}
		_, err := fmt.Fprintf(w, "VALID: A/A benchmark dir=%s status=%s conclusion=%s\n", result.Dir, status, DiagnosticConclusion)
		return err
	}
	if _, err := fmt.Fprintf(w, "INVALID: A/A benchmark dir=%s issues=%d\n", result.Dir, len(result.Issues)); err != nil {
		return err
	}
	for _, issue := range result.Issues {
		if _, err := fmt.Fprintf(w, "- %s\n", issue); err != nil {
			return err
		}
	}
	return nil
}

func RenderJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
