// Package benchmarkstudy checks prospective study applicability and implements
// separately versioned fixed-schedule execution. Preflight remains offline-only.
package benchmarkstudy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarksettings"
	"github.com/r314tive/postgres-experiment-workbench/internal/envfile"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	PreviewSchemaVersion = "pgworkbench.benchmark-study-preview/v1"
	PreviewConclusion    = "offline-plan-compatible"
)

type DesignRef struct {
	ID         string `json:"id"`
	Digest     string `json:"digest"`
	FileDigest string `json:"file_digest"`
}

type Applicability struct {
	SchemaVersion string `json:"schema_version"`
	Digest        string `json:"digest"`
}

type SpecRef struct {
	Spec                string `json:"spec"`
	SpecDigest          string `json:"spec_digest"`
	ProtocolDigest      string `json:"protocol_digest"`
	ComparisonKeyDigest string `json:"comparison_key_digest"`
	PGConfig            string `json:"pg_config"`
	PGConfigDigest      string `json:"pg_config_digest"`
}

type SampleSize struct {
	Units              int `json:"units"`
	Blocks             int `json:"blocks"`
	TrialsPerArm       int `json:"trials_per_arm"`
	IndividualRuns     int `json:"individual_runs"`
	RequiredValidUnits int `json:"required_valid_units"`
}

type Preview struct {
	SchemaVersion                   string                            `json:"schema_version"`
	Conclusion                      string                            `json:"conclusion"`
	SubjectDimension                string                            `json:"subject_dimension"`
	Design                          DesignRef                         `json:"design"`
	Calibration                     benchmarkdesign.CalibrationRef    `json:"calibration"`
	CalibrationPopulation           benchmarkdesign.Population        `json:"calibration_population"`
	CalibrationSpec                 SpecRef                           `json:"calibration_spec"`
	Applicability                   Applicability                     `json:"applicability"`
	Baseline                        SpecRef                           `json:"baseline"`
	Candidate                       SpecRef                           `json:"candidate"`
	SampleSize                      SampleSize                        `json:"sample_size"`
	PracticalRegressionThresholdPct float64                           `json:"practical_regression_threshold_pct"`
	Randomization                   benchmarkdesign.RandomizationPlan `json:"randomization"`
	Schedule                        []Unit                            `json:"schedule"`
	EffectiveSettingsNames          []string                          `json:"effective_settings_names"`
	Digest                          string                            `json:"digest"`
}

// Preflight verifies the full retained design/A/A closure before loading its
// calibration plan. The current catalog may be elsewhere than the relocated
// artifact root. No environment, host probe, file write, or runtime is involved.
func Preflight(root string, catalog speccatalog.Catalog, designInput, baselineInput, candidateInput string) (Preview, error) {
	return preflight(root, catalog, designInput, baselineInput, candidateInput, ProtocolSchemaVersion)
}

// Reconstruction alone may reopen a design with the historical percent model.
func preflight(root string, catalog speccatalog.Catalog, designInput, baselineInput, candidateInput, protocolVersion string) (Preview, error) {
	verified, err := benchmarkdesign.Verify(root, designInput)
	if err != nil {
		return Preview{}, fmt.Errorf("verify benchmark design: %w", err)
	}
	if !verified.IsValid() || verified.Design == nil || verified.Profile == nil {
		return Preview{}, fmt.Errorf("benchmark design verification failed: %s", strings.Join(verified.Issues, "; "))
	}
	if protocolVersion == ProtocolSchemaVersion && verified.Design.V1 != nil {
		return Preview{}, fmt.Errorf("design v1 is planning-only; study-run requires a log-ratio design v3")
	}
	design, err := verified.Design.RequireStudy()
	if err != nil {
		return Preview{}, err
	}
	switch protocolVersion {
	case ProtocolSchemaVersion:
		if design.SchemaVersion != benchmarkdesign.DesignSchemaVersionV3 {
			return Preview{}, fmt.Errorf("study-run requires a log-ratio design v3; regenerate the design from the retained A/A calibration")
		}
	case legacyProtocolSchemaVersion:
		if design.SchemaVersion != benchmarkdesign.DesignSchemaVersionV2 {
			return Preview{}, fmt.Errorf("historical study protocol requires a design v2")
		}
	default:
		return Preview{}, fmt.Errorf("unknown study protocol version")
	}
	// Verify establishes runs/benchmark-design/<id> as the canonical location.
	designDir, err := filepath.EvalSymlinks(verified.Dir)
	if err != nil {
		return Preview{}, err
	}
	artifactRoot := filepath.Dir(filepath.Dir(filepath.Dir(designDir)))
	calibration := verified.Profile.Calibration
	calibrationDir := filepath.Join(artifactRoot, "runs", "benchmark-aa", calibration.RunID)
	if calibration.RunRef != filepath.ToSlash(filepath.Join("runs", "benchmark-aa", calibration.RunID)) {
		return Preview{}, fmt.Errorf("calibration reference is not canonical")
	}
	aa, err := benchmarkaa.Verify(artifactRoot, calibrationDir)
	if err != nil {
		return Preview{}, fmt.Errorf("verify calibration: %w", err)
	}
	if !aa.IsValid() || aa.Result == nil || aa.Result.Digest != calibration.ResultDigest || aa.Result.SourceClosure.TreeDigest != calibration.SourceClosureTreeDigest {
		return Preview{}, fmt.Errorf("calibration no longer matches verified design")
	}
	arm := aa.Result.ArmA
	seriesDir := filepath.Join(artifactRoot, "runs", "benchmarks", arm.RunID)
	if arm.Ref != filepath.ToSlash(filepath.Join("runs", "benchmarks", arm.RunID)) {
		return Preview{}, fmt.Errorf("calibration series reference is not canonical")
	}
	series, err := benchmarkartifact.Verify(artifactRoot, seriesDir)
	if err != nil {
		return Preview{}, fmt.Errorf("verify calibration plan: %w", err)
	}
	seriesDigest, digestErr := evidence.DigestFile(filepath.Join(seriesDir, "result.json"))
	if !series.IsValid() || series.Plan == nil || digestErr != nil || seriesDigest != arm.ResultDigest {
		return Preview{}, fmt.Errorf("calibration plan no longer matches verified source closure")
	}
	calibrationPlan := *series.Plan
	if calibrationPlan.ComparisonKeyDigest != design.Population.ComparisonKeyDigest {
		return Preview{}, fmt.Errorf("calibration comparison key differs from design population")
	}
	baseline, err := benchmarkplan.Build(catalog, baselineInput)
	if err != nil {
		return Preview{}, fmt.Errorf("baseline study spec: %w", err)
	}
	candidate, err := benchmarkplan.Build(catalog, candidateInput)
	if err != nil {
		return Preview{}, fmt.Errorf("candidate study spec: %w", err)
	}
	applicability, err := checkApplicability(*design, calibrationPlan, baseline, candidate)
	if err != nil {
		return Preview{}, err
	}
	settingSet := map[string]bool{}
	for _, plan := range []benchmarkplan.Plan{baseline, candidate} {
		names, err := readStudySources(catalog.Root, plan)
		if err != nil {
			return Preview{}, fmt.Errorf("study source binding: %w", err)
		}
		for _, name := range names {
			settingSet[name] = true
		}
	}
	settings := make([]string, 0, len(settingSet))
	for name := range settingSet {
		settings = append(settings, name)
	}
	sort.Strings(settings)
	if err := benchmarksettings.ValidateNames(settings); err != nil {
		return Preview{}, err
	}
	schedule, err := BuildSchedule(design.Randomization.Algorithm, design.Randomization.Seed, design.SampleSize.FixedUnits)
	if err != nil {
		return Preview{}, err
	}
	// Bind the exact file bytes, refusing a concurrent replacement after Verify.
	designBytes, err := readVerifiedDesign(filepath.Join(designDir, "design.json"), *verified.Design)
	if err != nil {
		return Preview{}, err
	}
	n := design.SampleSize.FixedUnits
	preview := Preview{
		SchemaVersion: PreviewSchemaVersion, Conclusion: PreviewConclusion, SubjectDimension: "pg_config",
		Design:      DesignRef{ID: design.DesignID, Digest: design.Digest, FileDigest: evidence.DigestBytes(designBytes)},
		Calibration: calibration, CalibrationPopulation: design.Population, CalibrationSpec: specRef(calibrationPlan),
		Applicability: applicability, Baseline: specRef(baseline), Candidate: specRef(candidate),
		SampleSize:                      SampleSize{Units: n, Blocks: 2 * n, TrialsPerArm: 2 * n, IndividualRuns: 4 * n, RequiredValidUnits: n},
		PracticalRegressionThresholdPct: design.Effect.PracticalRegressionThresholdPct,
		Randomization:                   design.Randomization, Schedule: schedule, EffectiveSettingsNames: settings,
	}
	content, err := json.Marshal(preview)
	if err != nil {
		return Preview{}, err
	}
	preview.Digest = evidence.DigestBytes(content)
	return preview, nil
}

// readStudySources binds declarations and setting names to the exact bytes
// identified by Build, instead of trusting independently reopened mutable paths.
func readStudySources(root string, plan benchmarkplan.Plan) ([]string, error) {
	spec, err := readBoundSource(plan.SpecPath, plan.SpecDigest)
	if err != nil {
		return nil, err
	}
	values, err := envfile.ParseBytes(plan.Spec, spec)
	if err != nil {
		return nil, err
	}
	if err := benchmarkplan.VerifySpecDeclarations(plan, values); err != nil {
		return nil, fmt.Errorf("study spec declarations: %w", err)
	}
	workload, err := readBoundSource(plan.WorkloadPath, plan.WorkloadDigest)
	if err != nil {
		return nil, err
	}
	workloadValues, err := envfile.ParseBytes(plan.WorkloadSpec, workload)
	if err != nil {
		return nil, err
	}
	mode := workloadValues["PGBENCH_MODE"]
	if mode == "" {
		mode = "builtin"
	}
	if plan.WorkloadMode != mode || plan.WorkloadScript != workloadValues["PGBENCH_SCRIPT"] {
		return nil, fmt.Errorf("study workload declarations differ from plan")
	}
	if _, err := readBoundSource(plan.ExperimentPath, plan.ExperimentDigest); err != nil {
		return nil, err
	}
	if _, err := readBoundSource(plan.TargetTopologyPath, plan.TargetTopologyDigest); err != nil {
		return nil, err
	}
	if plan.WorkloadScript != "" {
		path := plan.WorkloadScript
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, filepath.FromSlash(path))
		}
		if _, err := readBoundSource(path, plan.WorkloadScriptDigest); err != nil {
			return nil, err
		}
	}
	config, err := readBoundSource(plan.PGConfigPath, plan.PGConfigDigest)
	if err != nil {
		return nil, err
	}
	if len(config) == 0 {
		return nil, fmt.Errorf("study PostgreSQL config must be non-empty")
	}
	return benchmarksettings.ConfigSettingNames(config)
}

func readVerifiedDesign(path string, verified benchmarkdesign.DesignDocument) ([]byte, error) {
	content, err := strictjson.ReadFile(path, 16<<20)
	if err != nil {
		return nil, err
	}
	canonical, err := json.MarshalIndent(verified, "", "  ")
	if err != nil || !bytes.Equal(content, append(canonical, '\n')) {
		return nil, fmt.Errorf("design changed during preflight")
	}
	return content, nil
}

func readBoundSource(path, digest string) ([]byte, error) {
	content, err := strictjson.ReadFile(path, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("read bounded study source: %w", err)
	}
	if evidence.DigestBytes(content) != digest {
		return nil, fmt.Errorf("study source changed since planning: %s", path)
	}
	return content, nil
}

func checkApplicability(design benchmarkdesign.DesignV2, calibration, baseline, candidate benchmarkplan.Plan) (Applicability, error) {
	want, err := benchmarkplan.StudyApplicabilityDigestV1(calibration)
	if err != nil {
		return Applicability{}, fmt.Errorf("calibration plan identity: %w", err)
	}
	for _, item := range []struct {
		role string
		plan benchmarkplan.Plan
	}{{"calibration", calibration}, {"baseline", baseline}, {"candidate", candidate}} {
		if item.plan.Class != "measurement" || item.plan.Driver != "pgbench" || !reflect.DeepEqual(item.plan.AllowedSubjectDifferences, []string{"pg_config"}) {
			return Applicability{}, fmt.Errorf("%s requires a measurement pgbench plan permitting exactly pg_config subjects", item.role)
		}
		got, err := benchmarkplan.StudyApplicabilityDigestV1(item.plan)
		if err != nil || got != want {
			return Applicability{}, fmt.Errorf("%s study applicability differs from calibration", item.role)
		}
		if item.role != "calibration" {
			if item.plan.Trials != design.SampleSize.FixedBlocks || item.plan.MinValidTrials != design.SampleSize.FixedBlocks {
				return Applicability{}, fmt.Errorf("%s study spec trials and min_valid_trials must both equal design fixed_blocks (%d); no overrides are applied", item.role, design.SampleSize.FixedBlocks)
			}
			if item.plan.RegressionThresholdPct == nil || *item.plan.RegressionThresholdPct != design.Effect.PracticalRegressionThresholdPct {
				return Applicability{}, fmt.Errorf("%s study spec regression threshold must equal the design practical regression threshold; no overrides are applied", item.role)
			}
		}
	}
	if baseline.PGConfig != calibration.PGConfig || baseline.PGConfigDigest != calibration.PGConfigDigest {
		return Applicability{}, fmt.Errorf("baseline pg_config must match the calibrated configuration identity")
	}
	if baseline.ComparisonKeyDigest != candidate.ComparisonKeyDigest {
		return Applicability{}, fmt.Errorf("baseline and candidate comparison keys differ")
	}
	if baseline.PGConfig == candidate.PGConfig || baseline.PGConfigDigest == candidate.PGConfigDigest {
		return Applicability{}, fmt.Errorf("pg_config study requires distinct baseline and candidate configuration names and bytes")
	}
	return Applicability{SchemaVersion: benchmarkplan.StudyApplicabilitySchemaVersion, Digest: want}, nil
}

func specRef(plan benchmarkplan.Plan) SpecRef {
	return SpecRef{Spec: plan.Spec, SpecDigest: plan.SpecDigest, ProtocolDigest: plan.ProtocolDigest, ComparisonKeyDigest: plan.ComparisonKeyDigest, PGConfig: plan.PGConfig, PGConfigDigest: plan.PGConfigDigest}
}

func RenderJSON(w io.Writer, preview Preview) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(preview)
}

func Render(w io.Writer, preview Preview) error {
	if _, err := fmt.Fprintf(w, "Study preflight: %s\nDesign: %s (%s)\nApplicability: %s (%s)\nBaseline: %s (%s)\nCandidate: %s (%s)\nUnits: %d; blocks: %d; trials per arm: %d; individual runs: %d\nRandomization: %s; seed: %d\nPreview digest: %s\nOffline plan compatibility only; not runtime readiness, achieved power, or a performance verdict.\n", preview.Conclusion, preview.Design.ID, preview.Design.Digest, preview.Applicability.SchemaVersion, preview.Applicability.Digest, preview.Baseline.Spec, preview.Baseline.ProtocolDigest, preview.Candidate.Spec, preview.Candidate.ProtocolDigest, preview.SampleSize.Units, preview.SampleSize.Blocks, preview.SampleSize.TrialsPerArm, preview.SampleSize.IndividualRuns, preview.Randomization.Algorithm, preview.Randomization.Seed, preview.Digest); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "Practical regression threshold: %g%%; required valid units: %d\n", preview.PracticalRegressionThresholdPct, preview.SampleSize.RequiredValidUnits); err != nil {
		return err
	}
	for _, unit := range preview.Schedule {
		if _, err := fmt.Fprintf(w, "Unit %d: %s,%s\n", unit.Index, unit.Orders[0], unit.Orders[1]); err != nil {
			return err
		}
	}
	return nil
}
