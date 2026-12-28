// Package benchmarkdesign turns one independently verified A/A calibration
// into an immutable noise profile and a prospective fixed-size study design.
// It is offline-only: it neither executes a benchmark nor changes an A/B run.
package benchmarkdesign

import (
	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
)

const (
	NoiseProfileSchemaVersion = "pgworkbench.benchmark-noise-profile/v1"
	NoiseProfileArtifactType  = "pgworkbench.benchmark-noise-profile"
	NoiseEstimatorVersion     = "counterbalanced-unit-noise/v1"
	NoiseProfileConclusion    = "calibration-only"

	DesignSchemaVersion = "pgworkbench.benchmark-design/v1"
	DesignArtifactType  = "pgworkbench.benchmark-design"
	DesignVersion       = "1.0.0"
	DesignConclusion    = "predeclared-design-only"

	UnitDefinition         = "complete-ab-ba-pair"
	UnitCenterMethod       = "arithmetic-mean-of-ab-and-ba-effects"
	NoiseScaleMethod       = "max-sample-sd-and-normal-consistent-mad"
	SampleSizeMethod       = "normal-approximation-counterbalanced-cluster-median/v1"
	PlanningAssumption     = "independent-symmetric-unit-centers-normal-approximation"
	EffectScale            = "direction-normalized-percent"
	EffectTarget           = "regression"
	RandomizationAlgorithm = "balanced-unit-orientation-splitmix64-fisher-yates/v1"
	AnalysisMethod         = "percentile-cluster-bootstrap-of-block-median"
	ExclusionPolicy        = "exclude-whole-incomplete-unit-no-replacement"
	StoppingRule           = "fixed-planned-units-no-extension"
	CalibrationUse         = "design-only-not-outcome"

	MinimumUnits = 5
	MaximumUnits = 50

	BundleSchemaVersion = "pgworkbench.benchmark-design-bundle/v1"
	BundleArtifactType  = "pgworkbench.benchmark-design-bundle"
	BundleInventoryName = "benchmark-design-bundle.json"
)

type CalibrationRef struct {
	RunID                   string `json:"run_id"`
	RunRef                  string `json:"run_ref"`
	ResultFileDigest        string `json:"result_file_digest"`
	ResultDigest            string `json:"result_digest"`
	ProtocolFileDigest      string `json:"protocol_file_digest"`
	ProtocolDigest          string `json:"protocol_digest"`
	SourceClosureTreeDigest string `json:"source_closure_tree_digest"`
}

type Population struct {
	Benchmark                 string   `json:"benchmark"`
	Subject                   string   `json:"subject"`
	Runtime                   string   `json:"runtime"`
	ComparisonKeyDigest       string   `json:"comparison_key_digest"`
	PrimaryMetric             string   `json:"primary_metric"`
	Direction                 string   `json:"direction"`
	QualificationPolicyDigest string   `json:"qualification_policy_digest"`
	StorageLabel              string   `json:"storage_label"`
	ClientPlacement           string   `json:"client_placement"`
	EffectiveSettingsNames    []string `json:"effective_settings_names"`
}

type NoiseUnit struct {
	Unit            int     `json:"unit"`
	ABEffectPct     float64 `json:"ab_effect_pct"`
	BAEffectPct     float64 `json:"ba_effect_pct"`
	CenterEffectPct float64 `json:"center_effect_pct"`
}

type NoiseEstimate struct {
	UnitDefinition       string  `json:"unit_definition"`
	CenterMethod         string  `json:"center_method"`
	ScaleMethod          string  `json:"scale_method"`
	UnitsN               int     `json:"units_n"`
	MeanEffectPct        float64 `json:"mean_effect_pct"`
	MedianEffectPct      float64 `json:"median_effect_pct"`
	SampleStddevPct      float64 `json:"sample_stddev_pct"`
	MADPct               float64 `json:"mad_pct"`
	RobustSigmaPct       float64 `json:"robust_sigma_pct"`
	ConservativeScalePct float64 `json:"conservative_scale_pct"`
}

type AADiagnostics struct {
	MedianEffectPct      float64                            `json:"median_effect_pct"`
	CILowPct             float64                            `json:"ci_low_pct"`
	CIHighPct            float64                            `json:"ci_high_pct"`
	CIWidthPct           float64                            `json:"ci_width_pct"`
	DispersionMADPct     float64                            `json:"dispersion_mad_pct"`
	OrderEffectPct       float64                            `json:"order_effect_pct"`
	TimeTrendPctPerBlock float64                            `json:"time_trend_pct_per_block"`
	Missingness          benchmarkaa.MissingnessDiagnostics `json:"missingness"`
}

type NoiseProfile struct {
	SchemaVersion    string         `json:"schema_version"`
	ArtifactType     string         `json:"artifact_type"`
	EstimatorVersion string         `json:"estimator_version"`
	ProfileID        string         `json:"profile_id"`
	Calibration      CalibrationRef `json:"calibration"`
	Population       Population     `json:"population"`
	Units            []NoiseUnit    `json:"units"`
	Estimate         NoiseEstimate  `json:"estimate"`
	AADiagnostics    AADiagnostics  `json:"aa_diagnostics"`
	Conclusion       string         `json:"conclusion"`
	Digest           string         `json:"digest"`
	// Log units replace the legacy percent units in v2. MarshalJSON and
	// UnmarshalJSON select closed wire types so scales can never be mixed.
	LogUnits    []LogNoiseUnit   `json:"-"`
	LogEstimate LogNoiseEstimate `json:"-"`
}

type FileRef struct {
	Path           string `json:"path"`
	Digest         string `json:"digest"`
	Size           int64  `json:"size"`
	SemanticDigest string `json:"semantic_digest"`
}

type EffectPlan struct {
	Scale                           string  `json:"scale"`
	Target                          string  `json:"target"`
	MinimumDetectableEffectPct      float64 `json:"minimum_detectable_effect_pct"`
	PracticalRegressionThresholdPct float64 `json:"practical_regression_threshold_pct"`
	BoundarySeparationPct           float64 `json:"boundary_separation_pct"`
}

type SampleSizePlan struct {
	Method                 string  `json:"method"`
	PlanningAssumption     string  `json:"planning_assumption"`
	ConfidenceLevel        float64 `json:"confidence_level"`
	PowerTarget            float64 `json:"power_target"`
	ConfidenceZ            float64 `json:"confidence_z"`
	PowerZ                 float64 `json:"power_z"`
	CalibrationScalePct    float64 `json:"calibration_scale_pct"`
	MinimumNoiseScalePct   float64 `json:"minimum_noise_scale_pct"`
	EffectiveBaseScalePct  float64 `json:"effective_base_scale_pct"`
	MedianEfficiencyFactor float64 `json:"median_efficiency_factor"`
	EffectiveSigmaPct      float64 `json:"effective_sigma_pct"`
	MinimumUnits           int     `json:"minimum_units"`
	MaximumUnits           int     `json:"maximum_units"`
	RawUnits               float64 `json:"raw_units"`
	FixedUnits             int     `json:"fixed_units"`
	FixedBlocks            int     `json:"fixed_blocks"`
	RequiredValidUnits     int     `json:"required_valid_units"`
}

type RandomizationPlan struct {
	Algorithm string `json:"algorithm"`
	Seed      uint64 `json:"seed"`
}

type AnalysisPlan struct {
	Method             string  `json:"method"`
	BootstrapResamples int     `json:"bootstrap_resamples"`
	ConfidenceLevel    float64 `json:"confidence_level"`
	Seed               uint64  `json:"seed"`
}

type Design struct {
	SchemaVersion                   string            `json:"schema_version"`
	ArtifactType                    string            `json:"artifact_type"`
	DesignVersion                   string            `json:"design_version"`
	DesignID                        string            `json:"design_id"`
	NoiseProfile                    FileRef           `json:"noise_profile"`
	Population                      Population        `json:"population"`
	Effect                          EffectPlan        `json:"effect"`
	SampleSize                      SampleSizePlan    `json:"sample_size"`
	Randomization                   RandomizationPlan `json:"randomization"`
	Analysis                        AnalysisPlan      `json:"analysis"`
	ExclusionPolicy                 string            `json:"exclusion_policy"`
	StoppingRule                    string            `json:"stopping_rule"`
	CalibrationUse                  string            `json:"calibration_use"`
	CalibrationOutcomeReuseAllowed  bool              `json:"calibration_outcome_reuse_allowed"`
	PostObservationExtensionAllowed bool              `json:"post_observation_extension_allowed"`
	Conclusion                      string            `json:"conclusion"`
	Digest                          string            `json:"digest"`
}

type Options struct {
	DesignID                        string
	MinimumDetectableEffectPct      float64
	PracticalRegressionThresholdPct float64
	ConfidenceLevel                 float64
	PowerTarget                     float64
	BootstrapResamples              int
	AnalysisSeed                    uint64
	RandomizationSeed               uint64
	MinimumNoiseScalePct            float64
	AssumeIndependentNormalCenters  bool
}

type Result struct {
	DesignUse string         `json:"design_use"`
	Dir       string         `json:"dir"`
	Profile   NoiseProfile   `json:"profile"`
	Design    DesignDocument `json:"design"`
}

type VerifyResult struct {
	Dir       string          `json:"dir"`
	Valid     bool            `json:"valid"`
	Issues    []string        `json:"issues"`
	Profile   *NoiseProfile   `json:"profile,omitempty"`
	Design    *DesignDocument `json:"design,omitempty"`
	DesignUse string          `json:"design_use"`
}

func (result VerifyResult) IsValid() bool { return len(result.Issues) == 0 }

type BundleInventory struct {
	SchemaVersion               string                     `json:"schema_version"`
	ArtifactType                string                     `json:"artifact_type"`
	DesignID                    string                     `json:"design_id"`
	DesignRef                   string                     `json:"design_ref"`
	DesignFileDigest            string                     `json:"design_file_digest"`
	DesignDigest                string                     `json:"design_digest"`
	NoiseProfileFileDigest      string                     `json:"noise_profile_file_digest"`
	NoiseProfileDigest          string                     `json:"noise_profile_digest"`
	CalibrationRunRef           string                     `json:"calibration_run_ref"`
	CalibrationResultFileDigest string                     `json:"calibration_result_file_digest"`
	ArmARef                     string                     `json:"arm_a_ref"`
	ArmAResultDigest            string                     `json:"arm_a_result_digest"`
	ArmBRef                     string                     `json:"arm_b_ref"`
	ArmBResultDigest            string                     `json:"arm_b_result_digest"`
	LinkedRunCount              int                        `json:"linked_run_count"`
	FileCount                   int                        `json:"file_count"`
	DirectoryCount              int                        `json:"directory_count"`
	TotalSizeBytes              int64                      `json:"total_size_bytes"`
	TreeDigest                  string                     `json:"tree_digest"`
	Files                       []artifactbundle.File      `json:"files"`
	Directories                 []artifactbundle.Directory `json:"directories"`
}

type BundleResult struct {
	DesignID   string `json:"design_id"`
	DesignDir  string `json:"design_dir"`
	Output     string `json:"output"`
	RootName   string `json:"root_name"`
	Files      int    `json:"files"`
	Bytes      int64  `json:"bytes"`
	Digest     string `json:"digest"`
	TreeDigest string `json:"tree_digest"`
	Series     int    `json:"series"`
	LinkedRuns int    `json:"linked_runs"`
}
