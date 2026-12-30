package benchmarkaa

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func Run(root string, catalog speccatalog.Catalog, input string, options Options) (Result, error) {
	options = withDefaults(options)
	if options.Subject == "" {
		options.Subject = input
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return Result{}, err
	}
	plan, err := benchmarkplan.Build(catalog, input)
	if err != nil {
		return Result{}, fmt.Errorf("build A/A benchmark plan: %w", err)
	}
	runID := options.RunID
	if runID == "" {
		runID = "aa-" + options.Now().UTC().Format("20060102_150405")
	}
	protocol, err := BuildProtocol(runID, options.Runtime, plan, options)
	if err != nil {
		return Result{}, err
	}

	aaParent, err := pathguard.EnsureDirectory(root, filepath.Join("runs", "benchmark-aa"), 0o755)
	if err != nil {
		return Result{}, fmt.Errorf("prepare A/A artifact parent: %w", err)
	}
	seriesParent, err := pathguard.EnsureDirectory(root, filepath.Join("runs", "benchmarks"), 0o755)
	if err != nil {
		return Result{}, fmt.Errorf("prepare benchmark series artifact parent: %w", err)
	}
	aaDir := filepath.Join(aaParent, runID)
	armADir := filepath.Join(seriesParent, protocol.ArmA.SeriesRunID)
	armBDir := filepath.Join(seriesParent, protocol.ArmB.SeriesRunID)
	if err := requireAbsent(aaDir, armADir, armBDir); err != nil {
		return Result{}, err
	}

	beforeOptions := options.Qualification
	beforeOptions.RecordedAt = options.Now().UTC()
	before, err := options.InspectHost(beforeOptions)
	if err != nil {
		return Result{}, fmt.Errorf("record before A/A host qualification: %w", err)
	}
	var nativeInstallation nativetoolchain.Installation
	if err := initializeArtifactDir(aaDir, func(stagingDir string) error {
		if protocol.Runtime == "native" {
			nativeInstallation, err = nativetoolchain.InspectBounded(options.SeriesOptions.NativeBindir)
			if err != nil {
				return fmt.Errorf("inspect A/A native toolchain before artifact reservation: %w", err)
			}
			if protocol.Subject.NativeToolchain == nil || nativeInstallation.Manifest.Digest != protocol.Subject.NativeToolchain.Digest {
				return fmt.Errorf("A/A native toolchain identity changed before artifact reservation")
			}
			if err := nativetoolchain.SnapshotBounded(nativeInstallation, filepath.Join(stagingDir, "toolchain")); err != nil {
				return fmt.Errorf("snapshot A/A native toolchain: %w", err)
			}
		}
		if err := writeJSON(filepath.Join(stagingDir, "protocol.json"), protocol); err != nil {
			return fmt.Errorf("write A/A protocol: %w", err)
		}
		beforePath := filepath.Join(stagingDir, "qualification", "before.json")
		if err := benchmarkqualify.WriteFile(beforePath, before); err != nil {
			return fmt.Errorf("write before A/A host qualification: %w", err)
		}
		verification, err := benchmarkqualify.VerifyFile(beforePath)
		if err != nil {
			return fmt.Errorf("verify before A/A host qualification: %w", err)
		}
		if !verification.Valid {
			return fmt.Errorf("verify before A/A host qualification: %s", strings.Join(verification.Issues, "; "))
		}
		return nil
	}); err != nil {
		return Result{RunID: runID}, err
	}

	armAOptions := seriesOptions(options, protocol, protocol.ArmA)
	armBOptions := seriesOptions(options, protocol, protocol.ArmB)
	armAExecution, err := benchmarkrun.Start(root, catalog, plan, armAOptions)
	if err != nil {
		return Result{RunID: runID, ArtifactDir: aaDir}, fmt.Errorf("start A/A arm A series: %w", err)
	}
	armBExecution, err := benchmarkrun.Start(root, catalog, plan, armBOptions)
	if err != nil {
		_, _ = armAExecution.Finish()
		return Result{RunID: runID, ArtifactDir: aaDir}, fmt.Errorf("start A/A arm B series: %w", err)
	}

	armA := benchmarkpaired.ExecutionArm{Role: RoleArmA, Execute: armAExecution.ExecuteTrial}
	armB := benchmarkpaired.ExecutionArm{Role: RoleArmB, Execute: armBExecution.ExecuteTrial}
	if protocol.Runtime == "native" {
		hook := func(_ benchmarkrun.Trial, _ error) error {
			return errors.Join(nativetoolchain.RevalidateBounded(nativeInstallation), options.StopNativeRuntime(root, nativeInstallation.Bindir, options.SeriesOptions.Getenv, options.Stdout, options.Stderr))
		}
		armA.AfterAttempt = hook
		armB.AfterAttempt = hook
	}
	scheduleErr := benchmarkpaired.ExecuteSchedule(protocol.Orders, armA, armB)

	armASeries, armAFinishErr := armAExecution.Finish()
	armBSeries, armBFinishErr := armBExecution.Finish()
	if !regularFile(filepath.Join(armASeries.ArtifactDir, "result.json")) {
		return Result{RunID: runID, ArtifactDir: aaDir}, errors.Join(scheduleErr, armAFinishErr, fmt.Errorf("A/A arm A series did not finalize"))
	}
	if !regularFile(filepath.Join(armBSeries.ArtifactDir, "result.json")) {
		return Result{RunID: runID, ArtifactDir: aaDir}, errors.Join(scheduleErr, armBFinishErr, fmt.Errorf("A/A arm B series did not finalize"))
	}

	afterOptions := options.Qualification
	afterOptions.RecordedAt = options.Now().UTC()
	after, err := options.InspectHost(afterOptions)
	if err != nil {
		return Result{RunID: runID, ArtifactDir: aaDir}, errors.Join(scheduleErr, fmt.Errorf("record after A/A host qualification: %w", err))
	}
	if err := benchmarkqualify.WriteFile(filepath.Join(aaDir, "qualification", "after.json"), after); err != nil {
		return Result{RunID: runID, ArtifactDir: aaDir}, fmt.Errorf("write after A/A host qualification: %w", err)
	}
	result, err := buildResult(root, aaDir, protocol, before, after, armASeries, armBSeries)
	if err != nil {
		return Result{RunID: runID, ArtifactDir: aaDir}, err
	}
	// Only return observations after the stored evidence verifies.
	invalid := Result{RunID: runID, ArtifactDir: aaDir, RunDir: result.RunDir, Status: "invalid"}
	if err := writeResultArtifacts(aaDir, result); err != nil {
		return invalid, err
	}
	verification, verifyErr := Verify(root, aaDir)
	if verifyErr != nil {
		return invalid, fmt.Errorf("verify produced A/A benchmark: %w", verifyErr)
	}
	if !verification.IsValid() {
		return invalid, fmt.Errorf("produced A/A benchmark is invalid: %s", strings.Join(verification.Issues, "; "))
	}
	if result.Status != "completed" {
		return result, errors.Join(scheduleErr, armAFinishErr, armBFinishErr, fmt.Errorf("A/A benchmark ended with status %s", result.Status))
	}
	return result, nil
}

func seriesOptions(options Options, protocol Protocol, arm ArmProtocol) benchmarkrun.Options {
	series := options.SeriesOptions
	series.Runtime = protocol.Runtime
	series.RunID = arm.SeriesRunID
	series.Subject = arm.Label
	series.Stdout = options.Stdout
	series.Stderr = options.Stderr
	series.Now = options.Now
	series.ABProtocolDigest = protocol.Digest
	series.ABEffectiveSettingNames = append([]string(nil), protocol.EffectiveSettings.Names...)
	series.SubjectDimension = "pg_config"
	return series
}

func buildResult(root, aaDir string, protocol Protocol, before, after benchmarkqualify.Artifact, armA, armB benchmarkrun.Series) (Result, error) {
	protocolRef, err := localFileRef(aaDir, filepath.Join(aaDir, "protocol.json"))
	if err != nil {
		return Result{}, err
	}
	beforeRef, err := localFileRef(aaDir, filepath.Join(aaDir, "qualification", "before.json"))
	if err != nil {
		return Result{}, err
	}
	afterRef, err := localFileRef(aaDir, filepath.Join(aaDir, "qualification", "after.json"))
	if err != nil {
		return Result{}, err
	}
	armARef, err := seriesRef(root, protocol.ArmA, armA)
	if err != nil {
		return Result{}, err
	}
	armBRef, err := seriesRef(root, protocol.ArmB, armB)
	if err != nil {
		return Result{}, err
	}
	sourceClosure, err := buildSourceClosure(root, armARef, armBRef, armA, armB)
	if err != nil {
		return Result{}, fmt.Errorf("bind A/A transitive source closure: %w", err)
	}
	blocks := DeriveBlocks(protocol, armA, armB)
	qualification := benchmarkpaired.AssessQualification(benchmarkpaired.QualificationContract{
		Policy: protocol.Qualification.Policy, PolicyDigest: protocol.Qualification.PolicyDigest,
		StorageLabel: protocol.Qualification.StorageLabel, ClientPlacement: protocol.Qualification.ClientPlacement,
		MaxBookendGapSeconds: protocol.MaxBookendGapSeconds,
	}, before, after, benchmarkpaired.SeriesArm{Role: RoleArmA, Series: armA}, benchmarkpaired.SeriesArm{Role: RoleArmB, Series: armB})
	settings := assessEffectiveSettings(protocol, armA, armB)
	diagnostics := deriveDiagnostics(protocol, blocks)
	status, reasons := deriveTerminal(protocol, armA, armB, blocks, qualification, settings, diagnostics)
	result := Result{
		SchemaVersion: RunSchemaVersion, ArtifactType: RunArtifactType, SchedulerVersion: SchedulerVersion,
		RunID: protocol.RunID, RunDir: ".", ProtocolRef: protocolRef,
		StartedAt: before.RecordedAt, FinishedAt: after.RecordedAt,
		ArmA: armARef, ArmB: armBRef, SourceClosure: sourceClosure, Blocks: blocks,
		Qualification:     QualificationResult{Before: beforeRef, After: afterRef, Assessment: qualification},
		EffectiveSettings: settings, Diagnostics: diagnostics,
		Status: status, Conclusion: DiagnosticConclusion, Reasons: reasons, ArtifactDir: aaDir,
	}
	result.Digest, err = resultDigest(result)
	return result, err
}

func DeriveBlocks(protocol Protocol, armA, armB benchmarkrun.Series) []Block {
	if protocol.BlocksPlanned < 2*benchmarkcompare.MinimumPairedUnits || protocol.BlocksPlanned > maxAAPlannedBlocks || protocol.BlocksPlanned%2 != 0 || benchmarkpaired.ValidateFixedOrders(protocol.Orders, protocol.BlocksPlanned) != nil {
		return []Block{}
	}
	blocks := make([]Block, protocol.BlocksPlanned)
	for index := 0; index < protocol.BlocksPlanned; index++ {
		block := Block{Number: index + 1, Unit: index/2 + 1, PlannedOrder: protocol.Orders[index], Executions: []BlockExecution{}, Status: "incomplete", Reasons: []string{}}
		roles := []string{RoleArmA, RoleArmB}
		if block.PlannedOrder == benchmarkpaired.OrderBA {
			roles[0], roles[1] = roles[1], roles[0]
		}
		trials := map[string][]benchmarkrun.Trial{RoleArmA: armA.Trials, RoleArmB: armB.Trials}
		seriesIDs := map[string]string{RoleArmA: armA.RunID, RoleArmB: armB.RunID}
		for position, role := range roles {
			if index >= len(trials[role]) {
				block.Reasons = append(block.Reasons, role+" trial was not executed")
				continue
			}
			trial := trials[role][index]
			execution := BlockExecution{Position: position + 1, Role: role, SeriesRunID: seriesIDs[role], Trial: trial.Trial, TrialRunID: trial.RunID, Status: trial.Status}
			if trial.PhaseTimeline != nil {
				execution.PhaseDigest = trial.PhaseTimeline.Digest
			}
			block.Executions = append(block.Executions, execution)
			if trial.Status != "passed" || trial.PrimaryValue == nil {
				block.Reasons = append(block.Reasons, fmt.Sprintf("%s trial is not a passed primary observation", role))
			}
		}
		if index < len(armA.Trials) && armA.Trials[index].Status == "passed" && armA.Trials[index].PrimaryValue != nil {
			block.ArmAValue = cloneFloat(armA.Trials[index].PrimaryValue)
		}
		if index < len(armB.Trials) && armB.Trials[index].Status == "passed" && armB.Trials[index].PrimaryValue != nil {
			block.ArmBValue = cloneFloat(armB.Trials[index].PrimaryValue)
		}
		if block.ArmAValue != nil && block.ArmBValue != nil {
			effect, effectErr := normalizedEffect(*block.ArmAValue, *block.ArmBValue, protocol.Direction)
			if effectErr == nil {
				block.EffectPct = &effect
				block.Status = "complete"
			} else {
				block.Status = "invalid"
				block.Reasons = append(block.Reasons, effectErr.Error())
			}
		}
		block.Reasons = uniqueSorted(block.Reasons)
		blocks[index] = block
	}
	return blocks
}

func assessEffectiveSettings(protocol Protocol, armA, armB benchmarkrun.Series) EffectiveSettingsAssessment {
	shared := benchmarkpaired.AssessEffectiveSettings(benchmarkpaired.EffectiveSettingsContract{
		ProtocolDigest: protocol.Digest, Names: protocol.EffectiveSettings.Names,
		TrialsPlanned: protocol.BlocksPlanned, CrossArmRule: benchmarkpaired.SettingsRequireEquality,
	}, benchmarkpaired.SeriesArm{Role: RoleArmA, Series: armA}, benchmarkpaired.SeriesArm{Role: RoleArmB, Series: armB})
	return EffectiveSettingsAssessment{
		Status: shared.Status, Names: append([]string(nil), shared.Names...),
		ArmAServerVersionNum: shared.BaselineServerVersionNum, ArmBServerVersionNum: shared.CandidateServerVersionNum,
		EffectiveDifferences: append([]string{}, shared.EffectiveDifferences...), Reasons: append([]string{}, shared.Reasons...),
	}
}

func deriveTerminal(protocol Protocol, armA, armB benchmarkrun.Series, blocks []Block, qualification benchmarkqualify.BookendAssessment, settings EffectiveSettingsAssessment, diagnostics Diagnostics) (string, []string) {
	var invalid, incomplete []string
	for _, item := range []struct {
		role   string
		series benchmarkrun.Series
	}{{RoleArmA, armA}, {RoleArmB, armB}} {
		if item.series.RunID == "" || len(item.series.Trials) != protocol.BlocksPlanned {
			invalid = append(invalid, item.role+" series did not complete the predeclared schedule")
		}
		switch item.series.Status {
		case "passed":
		case "inconclusive":
			incomplete = append(incomplete, item.role+" series is inconclusive")
		default:
			invalid = append(invalid, fmt.Sprintf("%s series status is %s", item.role, item.series.Status))
		}
		if item.series.Status != "passed" {
			for _, reason := range item.series.Reasons {
				incomplete = append(incomplete, item.role+" series: "+reason)
			}
		}
	}
	if len(blocks) != protocol.BlocksPlanned {
		invalid = append(invalid, "recorded block count differs from A/A protocol")
	}
	if settings.Status == "invalid" {
		invalid = append(invalid, settings.Reasons...)
		invalid = append(invalid, "effective pg_settings evidence is invalid")
	}
	if diagnostics.Status == "unavailable" {
		invalid = append(invalid, diagnostics.Reasons...)
	}
	if len(invalid) > 0 {
		return "invalid", uniqueSorted(append(invalid, incomplete...))
	}
	if qualification.Status != benchmarkqualify.BookendStatusRecordedPolicyPassed {
		incomplete = append(incomplete, qualification.Reasons...)
	}
	if settings.Status != "verified-equal" {
		incomplete = append(incomplete, settings.Reasons...)
		incomplete = append(incomplete, "effective pg_settings are not equal and stable across A/A arms")
	}
	if diagnostics.Status != "complete" {
		incomplete = append(incomplete, diagnostics.Reasons...)
	}
	if len(incomplete) > 0 {
		return "incomplete", uniqueSorted(incomplete)
	}
	return "completed", []string{}
}

func normalizedEffect(armA, armB float64, direction string) (float64, error) {
	if !finite(armA) || armA == 0 || !finite(armB) || armB == 0 {
		return 0, fmt.Errorf("block primary values must be finite and non-zero")
	}
	value := 100 * (armB/armA - 1)
	if direction == "lower" {
		value = 100 * (1 - armB/armA)
	}
	if !finite(value) {
		return 0, fmt.Errorf("block A/A effect is not finite")
	}
	return value, nil
}

func writeResultArtifacts(dir string, result Result) error {
	for _, block := range result.Blocks {
		name := fmt.Sprintf("%03d-%s.json", block.Number, strings.ToLower(block.PlannedOrder))
		if err := writeJSON(filepath.Join(dir, "blocks", name), block); err != nil {
			return err
		}
	}
	if err := writeFileAtomic(filepath.Join(dir, "blocks.tsv"), blocksTSVBytes(result.Blocks), 0o644); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "summary.md"), summaryBytes(result), 0o644); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "result.json"), result)
}

func blocksTSVBytes(blocks []Block) []byte {
	var out strings.Builder
	out.WriteString("block\tunit\torder\tstatus\tarm_a_value\tarm_b_value\teffect_pct\n")
	for _, block := range blocks {
		fmt.Fprintf(&out, "%d\t%d\t%s\t%s\t%s\t%s\t%s\n", block.Number, block.Unit, block.PlannedOrder, block.Status, optionalFloat(block.ArmAValue), optionalFloat(block.ArmBValue), optionalFloat(block.EffectPct))
	}
	return []byte(out.String())
}

func summaryBytes(result Result) []byte {
	var out strings.Builder
	out.WriteString("# PostgreSQL A/A Calibration\n\n")
	fmt.Fprintf(&out, "- Run: `%s`\n", result.RunID)
	fmt.Fprintf(&out, "- Status: `%s`\n", result.Status)
	fmt.Fprintf(&out, "- Conclusion: `%s`\n", result.Conclusion)
	fmt.Fprintf(&out, "- Arm A: `%s`\n", result.ArmA.RunID)
	fmt.Fprintf(&out, "- Arm B: `%s`\n", result.ArmB.RunID)
	fmt.Fprintf(&out, "- Complete valid units: `%d` / `%d`\n", result.Diagnostics.UnitsN, result.Diagnostics.TotalUnits)
	fmt.Fprintf(&out, "- Qualification: `%s`\n", result.Qualification.Assessment.Status)
	fmt.Fprintf(&out, "- Effective pg_settings: `%s`\n", result.EffectiveSettings.Status)
	if result.Diagnostics.MedianEffectPct != nil {
		fmt.Fprintf(&out, "- Median arm contrast: `%g%%`\n", *result.Diagnostics.MedianEffectPct)
	}
	if result.Diagnostics.CILowPct != nil && result.Diagnostics.CIHighPct != nil {
		fmt.Fprintf(&out, "- Confidence interval: `[%g%%, %g%%]`\n", *result.Diagnostics.CILowPct, *result.Diagnostics.CIHighPct)
	}
	if result.Diagnostics.DispersionMADPct != nil {
		fmt.Fprintf(&out, "- Dispersion MAD: `%g` percentage points\n", *result.Diagnostics.DispersionMADPct)
	}
	if result.Diagnostics.OrderEffectPct != nil {
		fmt.Fprintf(&out, "- Order contrast: `%g` percentage points\n", *result.Diagnostics.OrderEffectPct)
	}
	if result.Diagnostics.TimeTrendPctPerBlock != nil {
		fmt.Fprintf(&out, "- Time trend: `%g%%` per block\n", *result.Diagnostics.TimeTrendPctPerBlock)
	}
	if len(result.Reasons) > 0 {
		out.WriteString("\n## Reasons\n\n")
		for _, reason := range result.Reasons {
			fmt.Fprintf(&out, "- %s\n", reason)
		}
	}
	return []byte(out.String())
}

func resultDigest(result Result) (string, error) {
	copy := result
	copy.Digest = ""
	copy.ArtifactDir = ""
	content, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

func seriesRef(root string, arm ArmProtocol, series benchmarkrun.Series) (SeriesRef, error) {
	digest, err := evidence.DigestFile(filepath.Join(series.ArtifactDir, "result.json"))
	if err != nil {
		return SeriesRef{}, err
	}
	reference, err := filepath.Rel(root, series.ArtifactDir)
	if err != nil || !evidence.IsPortablePath(filepath.ToSlash(reference)) {
		return SeriesRef{}, fmt.Errorf("A/A series directory is outside artifact root")
	}
	return SeriesRef{Role: arm.Role, Label: arm.Label, RunID: series.RunID, Ref: filepath.ToSlash(reference), ResultDigest: digest}, nil
}

func localFileRef(base, path string) (FileRef, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return FileRef{}, err
	}
	if info.Mode() != aaArtifactFileMode || fileHasMultipleLinks(info) || info.Size() == 0 {
		return FileRef{}, fmt.Errorf("A/A artifact reference is not a non-empty regular non-hardlinked 0644 file: %s", path)
	}
	reference, err := filepath.Rel(base, path)
	if err != nil || !evidence.IsPortablePath(filepath.ToSlash(reference)) {
		return FileRef{}, fmt.Errorf("A/A artifact reference escapes its root")
	}
	digest, err := evidence.DigestFile(path)
	if err != nil {
		return FileRef{}, err
	}
	return FileRef{Path: filepath.ToSlash(reference), Digest: digest, Size: info.Size()}, nil
}

func initializeArtifactDir(path string, initialize func(string) error) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create A/A benchmark parent directory: %w", err)
	}
	if err := os.Mkdir(path, aaArtifactDirectoryMode); err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%w: %s", pathguard.ErrOutputExists, path)
		}
		return fmt.Errorf("reserve A/A benchmark directory: %w", err)
	}
	owned := true
	defer func() {
		if owned {
			_ = os.RemoveAll(path)
		}
	}()
	if err := os.Chmod(path, aaArtifactDirectoryMode); err != nil {
		return err
	}
	for _, name := range []string{"qualification", "blocks"} {
		directory := filepath.Join(path, name)
		if err := os.Mkdir(directory, aaArtifactDirectoryMode); err != nil {
			return err
		}
		if err := os.Chmod(directory, aaArtifactDirectoryMode); err != nil {
			return err
		}
	}
	if err := initialize(path); err != nil {
		return err
	}
	owned = false
	return nil
}

func requireAbsent(paths ...string) error {
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil {
			return fmt.Errorf("A/A benchmark target already exists: %s (%s)", path, info.Mode())
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func writeJSON(path string, value any) error {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(content, '\n'), 0o644)
}

func writeFileAtomic(path string, content []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".pgworkbench-aa-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(temporaryPath)
		}
	}()
	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := pathguard.PublishFileExclusive(temporaryPath, path); err != nil {
		return err
	}
	keep = true
	return nil
}

func regularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode() == aaArtifactFileMode && !fileHasMultipleLinks(info)
}

func optionalFloat(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'g', -1, 64)
}

func cloneFloat(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func uniqueSorted(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			seen[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func withDefaults(options Options) Options {
	if options.Runtime == "" {
		options.Runtime = options.SeriesOptions.Runtime
	}
	if options.Runtime == "" {
		options.Runtime = "docker"
	}
	if options.ArmALabel == "" {
		options.ArmALabel = "replicate-a"
	}
	if options.ArmBLabel == "" {
		options.ArmBLabel = "replicate-b"
	}
	if options.BootstrapResamples == 0 {
		options.BootstrapResamples = 10000
	}
	if options.ConfidenceLevel == 0 {
		options.ConfidenceLevel = 0.95
	}
	if options.MaxBookendGapSeconds == 0 {
		options.MaxBookendGapSeconds = defaultMaxBookendGapSeconds
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.InspectHost == nil {
		options.InspectHost = benchmarkqualify.Inspect
	}
	if options.StopNativeRuntime == nil {
		options.StopNativeRuntime = stopNativeRuntime
	}
	if options.Stdout == nil {
		options.Stdout = io.Discard
	}
	if options.Stderr == nil {
		options.Stderr = io.Discard
	}
	return options
}

func stopNativeRuntime(root, bindir string, getenv func(string) string, stdout, stderr io.Writer) error {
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
		return fmt.Errorf("stop native runtime with bound A/A toolchain %s: %w", bindir, err)
	}
	return nil
}
