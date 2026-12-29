package benchmarkstudy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func protocolDigest(p Protocol) (string, error) {
	p.Digest = ""
	content, err := json.Marshal(p)
	return evidence.DigestBytes(content), err
}

// VerifyProtocol checks the closed wire contract. Verify additionally reopens
// the complete design and source closure and rebuilds its embedded preview.
func VerifyProtocol(p Protocol) error {
	if (p.SchemaVersion != ProtocolSchemaVersion && p.SchemaVersion != legacyProtocolSchemaVersion) || !benchmarkrun.ValidRunID(p.RunID) || !benchmarkrun.ValidRunID(p.RunID+"-a-t100") || !benchmarkrun.ValidRunID(p.RunID+"-b-t100") {
		return fmt.Errorf("unsupported study protocol identity")
	}
	if p.Runtime != "native" && p.Runtime != "docker" || p.Runtime != p.Preview.CalibrationPopulation.Runtime {
		return fmt.Errorf("study runtime differs from calibration")
	}
	assumption := benchmarkdesign.PlanningAssumptionV3
	wantAnalysis := benchmarkdesign.AnalysisPlanV2{
		Method: benchmarkdesign.AnalysisMethodV3, UnitDefinition: benchmarkdesign.UnitDefinition,
		CenterMethod: benchmarkdesign.UnitCenterMethodV3, Estimand: benchmarkdesign.EstimandV3,
		RegressionCriterion: benchmarkdesign.RegressionCriterionV3, ConfidenceLevel: p.Analysis.ConfidenceLevel,
	}
	if p.SchemaVersion == legacyProtocolSchemaVersion {
		assumption = benchmarkdesign.PlanningAssumptionV2
		wantAnalysis.Method = benchmarkdesign.AnalysisMethodV2
		wantAnalysis.CenterMethod = benchmarkdesign.UnitCenterMethod
		wantAnalysis.Estimand = benchmarkdesign.EstimandV2
		wantAnalysis.RegressionCriterion = benchmarkdesign.RegressionCriterionV2
	} else if _, err := benchmarkeffect.RegressionPoints(p.Preview.PracticalRegressionThresholdPct, p.Preview.CalibrationPopulation.Direction); err != nil {
		return fmt.Errorf("study regression threshold: %w", err)
	}
	if p.ExecutionPolicy != ExecutionPolicy || p.PlanningAssumption != assumption {
		return fmt.Errorf("unsupported study execution policy or model")
	}
	preview := p.Preview
	wantDigest := preview.Digest
	preview.Digest = ""
	content, err := json.Marshal(preview)
	if err != nil || evidence.DigestBytes(content) != wantDigest || preview.SchemaVersion != PreviewSchemaVersion || preview.Conclusion != PreviewConclusion || preview.SubjectDimension != "pg_config" {
		return fmt.Errorf("study preview identity is invalid")
	}
	orders, err := BuildSchedule(preview.Randomization.Algorithm, preview.Randomization.Seed, preview.SampleSize.Units)
	if err != nil || !reflect.DeepEqual(orders, preview.Schedule) {
		return fmt.Errorf("study schedule differs from independent regeneration")
	}
	n := len(orders)
	if preview.SampleSize != (SampleSize{Units: n, Blocks: 2 * n, TrialsPerArm: 2 * n, IndividualRuns: 4 * n, RequiredValidUnits: n}) {
		return fmt.Errorf("study fixed population is inconsistent")
	}
	if p.Analysis != wantAnalysis || !studyFinite(p.Analysis.ConfidenceLevel) || p.Analysis.ConfidenceLevel < .8 || p.Analysis.ConfidenceLevel > .99 {
		return fmt.Errorf("study analysis does not match the protocol's design model")
	}
	policyDigest, err := benchmarkqualify.PolicyDigest(p.Qualification.Policy)
	population := preview.CalibrationPopulation
	if err != nil || policyDigest != p.Qualification.PolicyDigest || policyDigest != population.QualificationPolicyDigest || !benchmarkqualify.DecisionProfileComplete(p.Qualification.Policy) || p.MaxBookendGapSeconds <= 0 || p.MaxBookendGapSeconds > 9_007_199_254_740_991 {
		return fmt.Errorf("study requires the exact strict calibration qualification policy")
	}
	if p.Qualification.StorageLabel == "" || p.Qualification.StorageLabel != population.StorageLabel || p.Qualification.ClientPlacement == "" || p.Qualification.ClientPlacement != population.ClientPlacement || p.Qualification.ClientPlacement != p.Qualification.Policy.RequiredClientPlacement {
		return fmt.Errorf("study storage/client placement differs from calibration")
	}
	if p.Runtime == "native" && !evidence.IsDigest(p.NativeToolchainDigest) || p.Runtime == "docker" && p.NativeToolchainDigest != "" {
		return fmt.Errorf("study native toolchain binding is invalid")
	}
	for _, snapshot := range []artifactbundle.Snapshot{p.Inputs, p.CalibrationSources} {
		if len(snapshot.Files) == 0 || len(artifactbundle.Compare(snapshot, snapshot)) != 0 {
			return fmt.Errorf("study source inventory is invalid")
		}
	}
	digest, err := protocolDigest(p)
	if err != nil || digest != p.Digest {
		return fmt.Errorf("study protocol digest mismatch")
	}
	return nil
}

func prepareRun(root string, catalog speccatalog.Catalog, designInput, baselineInput, candidateInput string, options Options) (preparedRun, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return preparedRun{}, err
	}
	catalogRoot, err := filepath.EvalSymlinks(catalog.Root)
	if err != nil || root != catalogRoot {
		return preparedRun{}, fmt.Errorf("study execution catalog must belong to runtime root")
	}
	if !benchmarkrun.ValidRunID(options.RunID) || !benchmarkrun.ValidRunID(options.RunID+"-a-t100") || !benchmarkrun.ValidRunID(options.RunID+"-b-t100") {
		return preparedRun{}, fmt.Errorf("invalid study run id")
	}
	preview, err := Preflight(root, catalog, designInput, baselineInput, candidateInput)
	if err != nil {
		return preparedRun{}, err
	}
	baseline, err := benchmarkplan.Build(catalog, baselineInput)
	if err != nil {
		return preparedRun{}, err
	}
	candidate, err := benchmarkplan.Build(catalog, candidateInput)
	if err != nil {
		return preparedRun{}, err
	}
	if specRef(baseline) != preview.Baseline || specRef(candidate) != preview.Candidate {
		return preparedRun{}, fmt.Errorf("study inputs changed after preflight")
	}
	verified, err := benchmarkdesign.Verify(root, designInput)
	if err != nil || !verified.IsValid() || verified.Design == nil || verified.Design.V2 == nil || verified.Design.V2.SchemaVersion != benchmarkdesign.DesignSchemaVersionV3 {
		return preparedRun{}, fmt.Errorf("study design changed after preflight: %v", err)
	}
	design := verified.Design.V2
	if design.Digest != preview.Design.Digest {
		return preparedRun{}, fmt.Errorf("study design identity changed")
	}
	designRoot := filepath.Dir(filepath.Dir(filepath.Dir(verified.Dir)))
	calibration, series, refs, err := calibrationClosure(designRoot, preview)
	if err != nil {
		return preparedRun{}, err
	}
	for _, s := range series {
		if s.RunID == options.RunID+"-a" || s.RunID == options.RunID+"-b" {
			return preparedRun{}, fmt.Errorf("study cannot reuse calibration series identities")
		}
		for _, trial := range s.Trials {
			for _, suffix := range []string{"-a", "-b"} {
				for number := 1; number <= preview.SampleSize.TrialsPerArm; number++ {
					if trial.RunID == fmt.Sprintf("%s%s-t%03d", options.RunID, suffix, number) {
						return preparedRun{}, fmt.Errorf("study cannot reuse calibration trial identities")
					}
				}
			}
		}
	}
	policyDigest, err := benchmarkqualify.PolicyDigest(options.Qualification.Policy)
	if err != nil {
		return preparedRun{}, err
	}
	p := Protocol{SchemaVersion: ProtocolSchemaVersion, RunID: options.RunID, Runtime: options.Runtime, Preview: preview, Analysis: design.Analysis, PlanningAssumption: design.SampleSize.PlanningAssumption, ExecutionPolicy: ExecutionPolicy,
		Qualification: QualificationProtocol{Policy: options.Qualification.Policy, PolicyDigest: policyDigest, StorageLabel: options.Qualification.StorageLabel, ClientPlacement: options.Qualification.ClientPlacement}, MaxBookendGapSeconds: options.MaxBookendGapSeconds}
	var nativeManifest *nativetoolchain.Manifest
	if p.Runtime == "native" {
		if calibration.Subject.NativeToolchain == nil || len(series) == 0 || series[0].Environment == nil {
			return preparedRun{}, fmt.Errorf("native calibration has no verified toolchain identity")
		}
		manifestPath, err := safeJoin(designRoot, series[0].Environment.NativeToolchainManifestRef)
		if err != nil {
			return preparedRun{}, err
		}
		manifest, err := nativetoolchain.VerifySnapshotBounded(filepath.Dir(manifestPath), calibration.Subject.NativeToolchain.Digest)
		if err != nil {
			return preparedRun{}, err
		}
		installation := nativetoolchain.Installation{Bindir: options.SeriesOptions.NativeBindir, Manifest: manifest}
		if err := nativetoolchain.RevalidateBytesBounded(installation); err != nil {
			return preparedRun{}, fmt.Errorf("native study bytes differ from calibration: %w", err)
		}
		p.NativeToolchainDigest = manifest.Digest
		nativeManifest = &manifest
	}
	parent, err := pathguard.EnsureDirectory(root, filepath.Join("runs", "benchmark-study"), 0o755)
	if err != nil {
		return preparedRun{}, err
	}
	dir := filepath.Join(parent, p.RunID)
	for _, path := range []string{dir, filepath.Join(root, "runs", "benchmarks", p.RunID+"-a"), filepath.Join(root, "runs", "benchmarks", p.RunID+"-b")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return preparedRun{}, fmt.Errorf("study output already exists or cannot be reserved: %s", path)
		}
	}
	for _, suffix := range []string{"-a", "-b"} {
		for number := 1; number <= preview.SampleSize.TrialsPerArm; number++ {
			path := filepath.Join(root, "runs", fmt.Sprintf("%s%s-t%03d", p.RunID, suffix, number))
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return preparedRun{}, fmt.Errorf("planned study trial output already exists or is unavailable: %s", path)
			}
		}
	}
	stage, err := os.MkdirTemp(parent, ".study-prepare-")
	if err != nil {
		return preparedRun{}, err
	}
	defer os.RemoveAll(stage)
	for _, name := range []string{"inputs", "evidence", "qualification"} {
		if _, err := stageDirectory(stage, name); err != nil {
			return preparedRun{}, err
		}
	}
	if err := snapshotInputs(catalog.Root, filepath.Join(stage, "inputs"), baseline, candidate); err != nil {
		return preparedRun{}, err
	}
	refs = append(refs, filepath.ToSlash(filepath.Join("runs", "benchmark-design", preview.Design.ID)))
	if err := copyRoots(designRoot, filepath.Join(stage, "evidence"), refs); err != nil {
		return preparedRun{}, err
	}
	stagedPreview, err := Preflight(filepath.Join(stage, "evidence"), speccatalog.New(filepath.Join(stage, "inputs")), preview.Design.ID, preview.Baseline.Spec, preview.Candidate.Spec)
	if err != nil || !reflect.DeepEqual(stagedPreview, preview) {
		return preparedRun{}, fmt.Errorf("retained study inputs/design do not match preflight: %v", err)
	}
	p.Inputs, err = artifactbundle.Scan(filepath.Join(stage, "inputs"), "")
	if err != nil {
		return preparedRun{}, err
	}
	p.CalibrationSources, err = artifactbundle.Scan(filepath.Join(stage, "evidence"), "")
	if err != nil {
		return preparedRun{}, err
	}
	p.Digest, err = protocolDigest(p)
	if err != nil {
		return preparedRun{}, err
	}
	if err := VerifyProtocol(p); err != nil {
		return preparedRun{}, err
	}
	if err := writeJSON(filepath.Join(stage, "protocol.json"), p); err != nil {
		return preparedRun{}, err
	}
	// Reserve exclusively; publish only into this call's newly owned directory.
	// An interrupted publish is an incomplete reservation, never a resumable run.
	if err := os.Mkdir(dir, 0o755); err != nil {
		return preparedRun{}, err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return preparedRun{}, err
	}
	for _, name := range []string{"inputs", "evidence", "qualification", "protocol.json"} {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(dir, name)); err != nil {
			return preparedRun{}, err
		}
	}
	return preparedRun{Dir: dir, Protocol: p, Baseline: baseline, Candidate: candidate, NativeExpectedManifest: nativeManifest}, nil
}

func calibrationClosure(root string, preview Preview) (benchmarkaa.Protocol, []benchmarkrun.Series, []string, error) {
	aaDir, err := safeJoin(root, preview.Calibration.RunRef)
	if err != nil {
		return benchmarkaa.Protocol{}, nil, nil, err
	}
	checked, err := benchmarkaa.Verify(root, aaDir)
	if err != nil || !checked.IsValid() || checked.Result == nil {
		return benchmarkaa.Protocol{}, nil, nil, fmt.Errorf("invalid calibration closure: %v", err)
	}
	var protocol benchmarkaa.Protocol
	if err := readJSON(filepath.Join(aaDir, "protocol.json"), &protocol); err != nil {
		return protocol, nil, nil, err
	}
	refs := []string{preview.Calibration.RunRef}
	series := []benchmarkrun.Series{}
	for _, arm := range []benchmarkaa.SeriesRef{checked.Result.ArmA, checked.Result.ArmB} {
		path, err := safeJoin(root, arm.Ref)
		if err != nil {
			return protocol, nil, nil, err
		}
		verified, err := benchmarkartifact.Verify(root, path)
		if err != nil || !verified.IsValid() || verified.Series == nil {
			return protocol, nil, nil, fmt.Errorf("invalid calibration series: %v", err)
		}
		series = append(series, *verified.Series)
		refs = append(refs, arm.Ref)
		for _, trial := range verified.Series.Trials {
			refs = append(refs, trial.RunRef)
		}
	}
	return protocol, series, refs, nil
}

// Only for descendants of this preparation's private staging directory.
// The inventory requires 0755 even if the caller's umask is more restrictive.
// Never change the permissions of the stage itself or the source catalog.
func stageDirectory(root, relative string) (string, error) {
	dir, err := pathguard.EnsureDirectory(root, relative, artifactbundle.DirectoryMode)
	if err != nil {
		return "", err
	}
	for path := relative; path != "."; path = filepath.Dir(path) {
		if err := os.Chmod(filepath.Join(root, path), artifactbundle.DirectoryMode); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func snapshotInputs(root, destination string, plans ...benchmarkplan.Plan) error {
	seen := map[string]string{}
	for _, plan := range plans {
		if _, err := readStudySources(root, plan); err != nil {
			return err
		}
		inputs := []struct{ source, relative, digest string }{
			{plan.SpecPath, "benchmarks/" + plan.Spec + ".env", plan.SpecDigest},
			{plan.ExperimentPath, "experiments/" + plan.ExperimentSpec + ".env", plan.ExperimentDigest},
			{plan.WorkloadPath, "workloads/" + plan.WorkloadSpec + ".env", plan.WorkloadDigest},
			{plan.PGConfigPath, "configs/" + plan.PGConfig + "/postgresql.conf", plan.PGConfigDigest},
			{plan.TargetTopologyPath, "topologies/" + plan.TargetTopology + ".env", plan.TargetTopologyDigest},
		}
		if plan.WorkloadScript != "" {
			inputs = append(inputs, struct{ source, relative, digest string }{filepath.Join(root, filepath.FromSlash(plan.WorkloadScript)), plan.WorkloadScript, plan.WorkloadScriptDigest})
		}
		for _, input := range inputs {
			if !evidence.IsPortablePath(input.relative) {
				return fmt.Errorf("study input path is not portable")
			}
			canonical, err := safeJoin(root, input.relative)
			if err != nil {
				return err
			}
			actual, err := filepath.Abs(input.source)
			if err == nil {
				actual, err = filepath.EvalSymlinks(actual)
			}
			if err != nil || actual != canonical {
				return fmt.Errorf("study input is not its canonical catalog source")
			}
			content, err := readBoundSource(canonical, input.digest)
			if err != nil {
				return err
			}
			if previous, exists := seen[input.relative]; exists {
				if previous != input.digest {
					return fmt.Errorf("study input collision")
				}
				continue
			}
			parent, err := stageDirectory(destination, filepath.Dir(filepath.FromSlash(input.relative)))
			if err != nil {
				return err
			}
			if err := writeExclusive(filepath.Join(parent, filepath.Base(input.relative)), content); err != nil {
				return err
			}
			seen[input.relative] = input.digest
		}
	}
	return nil
}

func copyRoots(source, destination string, refs []string) error {
	refs = append([]string{}, refs...)
	sort.Strings(refs)
	previous := ""
	for _, ref := range refs {
		if ref == previous {
			continue
		}
		previous = ref
		path, err := safeJoin(source, ref)
		if err != nil {
			return err
		}
		if err := artifactbundle.CopyTree(path, filepath.Join(destination, filepath.FromSlash(ref))); err != nil {
			return err
		}
	}
	return nil
}

func safeJoin(root, reference string) (string, error) {
	if !evidence.IsPortablePath(reference) {
		return "", fmt.Errorf("nonportable study reference")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, filepath.FromSlash(reference))
	current := root
	for _, part := range strings.Split(reference, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("study reference traverses a symlink")
		}
	}
	return path, nil
}
