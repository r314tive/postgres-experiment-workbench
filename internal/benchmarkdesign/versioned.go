package benchmarkdesign

import (
	"encoding/json"
	"fmt"

	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	DesignSchemaVersionV2 = "pgworkbench.benchmark-design/v2"
	DesignVersionV2       = "2.0.0"
	SampleSizeMethodV2    = "noncentral-t-unit-mean-enumeration/v2"
	PlanningAssumptionV2  = "independent-identically-distributed-normal-unit-centers-common-calibration-study-variance"
	AnalysisMethodV2      = "student-t-interval-of-unit-center-mean/v2"
	EstimandV2            = "population-mean-of-complete-ab-ba-unit-centers"
	RegressionCriterionV2 = "upper-two-sided-ci-below-negative-practical-threshold"
	PowerScopeV2          = "conditional-on-model-and-true-sigma-at-most-planning-sigma"
	SigmaBoundCoverageV2  = 0.95
	// A margin much larger than the integration error keeps near-target plans
	// conservative. It is part of the versioned numerical contract.
	PowerNumericalMarginV2 = 1e-8
)

type SigmaPlanV2 struct {
	Method                 string  `json:"method"`
	CalibrationUnits       int     `json:"calibration_units"`
	DegreesOfFreedom       int     `json:"degrees_of_freedom"`
	SampleStddevPct        float64 `json:"sample_stddev_pct"`
	UpperBoundCoverage     float64 `json:"upper_bound_coverage"`
	ChiSquareLowerQuantile float64 `json:"chi_square_lower_quantile"`
	UpperBoundPct          float64 `json:"upper_bound_pct"`
	MinimumNoiseScalePct   float64 `json:"minimum_noise_scale_pct"`
	PlanningSigmaPct       float64 `json:"planning_sigma_pct"`
	// Log is the alternative v3 wire contract. Percent-scale sigma fields
	// above are never populated for v3.
	Log *SigmaPlanV3 `json:"-"`
}

type PowerCandidateV2 struct {
	Units            int     `json:"units"`
	DegreesOfFreedom int     `json:"degrees_of_freedom"`
	CriticalT        float64 `json:"critical_t"`
	Noncentrality    float64 `json:"noncentrality"`
	PlanningPower    float64 `json:"planning_power"`
}

type SampleSizePlanV2 struct {
	Method                  string             `json:"method"`
	PlanningAssumption      string             `json:"planning_assumption"`
	AssumptionsAcknowledged bool               `json:"assumptions_acknowledged"`
	ConfidenceLevel         float64            `json:"confidence_level"`
	PowerTarget             float64            `json:"power_target"`
	PowerScope              string             `json:"power_scope"`
	NumericalPowerMargin    float64            `json:"numerical_power_margin"`
	Noise                   SigmaPlanV2        `json:"noise"`
	MinimumUnits            int                `json:"minimum_units"`
	MaximumUnits            int                `json:"maximum_units"`
	Candidates              []PowerCandidateV2 `json:"candidates"`
	FixedUnits              int                `json:"fixed_units"`
	FixedBlocks             int                `json:"fixed_blocks"`
	RequiredValidUnits      int                `json:"required_valid_units"`
}

type AnalysisPlanV2 struct {
	Method              string  `json:"method"`
	UnitDefinition      string  `json:"unit_definition"`
	CenterMethod        string  `json:"center_method"`
	Estimand            string  `json:"estimand"`
	ConfidenceLevel     float64 `json:"confidence_level"`
	RegressionCriterion string  `json:"regression_criterion"`
}

// DesignV2 is the common Student-t design shape. SchemaVersion discriminates
// legacy percent centers from log centers; the sigma wire formats are disjoint.
type DesignV2 struct {
	SchemaVersion                   string            `json:"schema_version"`
	ArtifactType                    string            `json:"artifact_type"`
	DesignVersion                   string            `json:"design_version"`
	DesignID                        string            `json:"design_id"`
	NoiseProfile                    FileRef           `json:"noise_profile"`
	Population                      Population        `json:"population"`
	Effect                          EffectPlan        `json:"effect"`
	SampleSize                      SampleSizePlanV2  `json:"sample_size"`
	Randomization                   RandomizationPlan `json:"randomization"`
	Analysis                        AnalysisPlanV2    `json:"analysis"`
	ExclusionPolicy                 string            `json:"exclusion_policy"`
	StoppingRule                    string            `json:"stopping_rule"`
	CalibrationUse                  string            `json:"calibration_use"`
	CalibrationOutcomeReuseAllowed  bool              `json:"calibration_outcome_reuse_allowed"`
	PostObservationExtensionAllowed bool              `json:"post_observation_extension_allowed"`
	Conclusion                      string            `json:"conclusion"`
	Digest                          string            `json:"digest"`
}

// DesignDocument is a closed versioned union. Its wire form is the underlying
// artifact, without an envelope. Required/unknown/duplicate fields are checked
// against the selected concrete type, including when used by Load or a CLI.
type DesignDocument struct {
	V1 *Design   `json:"-"`
	V2 *DesignV2 `json:"-"`
}

func (d DesignDocument) MarshalJSON() ([]byte, error) {
	if d.V1 != nil && d.V2 == nil {
		return json.Marshal(d.V1)
	}
	if d.V2 != nil && d.V1 == nil {
		return json.Marshal(d.V2)
	}
	return nil, fmt.Errorf("benchmark design must contain exactly one supported version")
}

func (d *DesignDocument) UnmarshalJSON(data []byte) error {
	var header struct {
		SchemaVersion string `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	var parsed DesignDocument
	switch header.SchemaVersion {
	case DesignSchemaVersion:
		var v Design
		if err := strictjson.ParseRequired(data, &v); err != nil {
			return err
		}
		parsed.V1 = &v
	case DesignSchemaVersionV2, DesignSchemaVersionV3:
		var v DesignV2
		if err := strictjson.ParseRequired(data, &v); err != nil {
			return err
		}
		if (v.SchemaVersion == DesignSchemaVersionV3) != (v.SampleSize.Noise.Log != nil) {
			return fmt.Errorf("noise scale conflicts with benchmark-design version")
		}
		parsed.V2 = &v
	default:
		return fmt.Errorf("unsupported benchmark-design schema version %q", header.SchemaVersion)
	}
	*d = parsed
	return nil
}

type designMetadata struct {
	DesignID     string
	NoiseProfile FileRef
	Population   Population
	Digest       string
}

func (d DesignDocument) metadata() designMetadata {
	if d.V2 != nil {
		return designMetadata{d.V2.DesignID, d.V2.NoiseProfile, d.V2.Population, d.V2.Digest}
	}
	if d.V1 != nil {
		return designMetadata{d.V1.DesignID, d.V1.NoiseProfile, d.V1.Population, d.V1.Digest}
	}
	return designMetadata{}
}

func (d DesignDocument) ID() string          { return d.metadata().DesignID }
func (d DesignDocument) DigestValue() string { return d.metadata().Digest }
func (d DesignDocument) Units() int {
	if d.V2 != nil {
		return d.V2.SampleSize.FixedUnits
	}
	if d.V1 != nil {
		return d.V1.SampleSize.FixedUnits
	}
	return 0
}
func (d DesignDocument) Blocks() int {
	if d.V2 != nil {
		return d.V2.SampleSize.FixedBlocks
	}
	if d.V1 != nil {
		return d.V1.SampleSize.FixedBlocks
	}
	return 0
}
func (d DesignDocument) ConclusionText() string {
	if d.V2 != nil {
		return d.V2.Conclusion
	}
	if d.V1 != nil {
		return d.V1.Conclusion
	}
	return ""
}
func (d DesignDocument) UseStatus() string {
	if d.V2 != nil && d.V1 == nil {
		return "model-conditional-planning-only"
	}
	if d.V1 != nil && d.V2 == nil {
		return "legacy-planning-only"
	}
	return "invalid"
}

// RequireV2 is restricted to the legacy percent-scale Student-t contract.
func (d DesignDocument) RequireV2() (*DesignV2, error) {
	if d.V2 == nil || d.V1 != nil {
		return nil, fmt.Errorf("legacy design is planning-only; a new v2 design is required")
	}
	if err := validateDesignV2(*d.V2); err != nil {
		return nil, err
	}
	return d.V2, nil
}

// RequireStudy validates either replayable Student-t contract. Fresh execution
// must additionally require DesignSchemaVersionV3 and check applicability.
func (d DesignDocument) RequireStudy() (*DesignV2, error) {
	if d.V2 == nil || d.V1 != nil {
		return nil, fmt.Errorf("legacy design is planning-only; a Student-t design is required")
	}
	if err := d.validate(); err != nil {
		return nil, err
	}
	return d.V2, nil
}

func (d DesignDocument) validate() error {
	if d.V1 != nil && d.V2 == nil {
		return validateDesign(*d.V1)
	}
	if d.V2 != nil && d.V1 == nil {
		return validateStudyDesign(*d.V2, d.V2.SchemaVersion)
	}
	return fmt.Errorf("benchmark design must contain exactly one supported version")
}

func (d DesignDocument) rederive(profile NoiseProfile, profileBytes []byte) (DesignDocument, error) {
	if d.V2 != nil && d.V1 == nil {
		v := d.V2
		derived, err := deriveStudyDesign(v.SchemaVersion, profile, profileBytes, v.options())
		return DesignDocument{V2: &derived}, err
	}
	if d.V1 != nil && d.V2 == nil {
		v := d.V1
		options := Options{DesignID: v.DesignID, MinimumDetectableEffectPct: v.Effect.MinimumDetectableEffectPct, PracticalRegressionThresholdPct: v.Effect.PracticalRegressionThresholdPct, ConfidenceLevel: v.SampleSize.ConfidenceLevel, PowerTarget: v.SampleSize.PowerTarget, BootstrapResamples: v.Analysis.BootstrapResamples, AnalysisSeed: v.Analysis.Seed, RandomizationSeed: v.Randomization.Seed, MinimumNoiseScalePct: v.SampleSize.MinimumNoiseScalePct}
		derived, err := deriveDesign(v.DesignID, profile, profileBytes, options)
		return DesignDocument{V1: &derived}, err
	}
	return DesignDocument{}, fmt.Errorf("unsupported benchmark design")
}
