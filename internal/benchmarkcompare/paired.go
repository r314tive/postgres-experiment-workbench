package benchmarkcompare

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	// MinimumPairedUnits is the smallest predeclared complete AB/BA population
	// accepted by the paired decision path.
	MinimumPairedUnits = 5
	// PairedDiagnosticsVersion identifies the decision-free paired calculation
	// contract independently from any artifact schema version.
	PairedDiagnosticsVersion = "1.0.0"

	minimumPairedBootstrapResamples = 1000
	maximumPairedBootstrapResamples = 1000000
	pairedDesign                    = "paired-counterbalanced-ab-ba"
	// PairedBootstrapMethod identifies the v4 estimator. The old block
	// estimator is retained for A/B v3 replay and A/A v1 diagnostics only.
	PairedBootstrapMethod   = "percentile-cluster-bootstrap-of-unit-log-ratio-median"
	PairedBootstrapMethodV3 = "percentile-cluster-bootstrap-of-block-median"
)

// PairedBlock records one subject-order block within a counterbalance unit.
// Baseline and Candidate are mandatory finite positive values only when Valid
// is true; failed execution blocks commonly have no primary metric value.
type PairedBlock struct {
	Valid     bool    `json:"valid"`
	Baseline  float64 `json:"baseline"`
	Candidate float64 `json:"candidate"`
}

// CounterbalanceUnit contains exactly one AB and one BA block. Keeping the two
// orders in the type prevents a caller from constructing an incomplete unit.
type CounterbalanceUnit struct {
	AB PairedBlock `json:"ab"`
	BA PairedBlock `json:"ba"`
}

// PairedOptions is deliberately explicit: invalid or omitted statistical
// gates never fall back to permissive defaults.
type PairedOptions struct {
	Direction              string   `json:"direction"`
	RegressionThresholdPct *float64 `json:"regression_threshold_pct,omitempty"`
	MinUnits               int      `json:"min_units"`
	BootstrapResamples     int      `json:"bootstrap_resamples"`
	ConfidenceLevel        float64  `json:"confidence_level"`
	Seed                   uint64   `json:"seed"`
}

// PairedDiagnosticOptions contains only the declared statistical population
// and resampling contract. It deliberately has no decision threshold.
type PairedDiagnosticOptions struct {
	Direction          string  `json:"direction"`
	MinUnits           int     `json:"min_units"`
	BootstrapResamples int     `json:"bootstrap_resamples"`
	ConfidenceLevel    float64 `json:"confidence_level"`
	Seed               uint64  `json:"seed"`
}

// PairedUnitEffect preserves the normalized effect for each block and whether
// the complete unit was eligible for the statistical population.
type PairedUnitEffect struct {
	UnitIndex   int      `json:"unit_index"`
	Eligible    bool     `json:"eligible"`
	ABEffectPct *float64 `json:"ab_effect_pct,omitempty"`
	BAEffectPct *float64 `json:"ba_effect_pct,omitempty"`
	LogRatio    *float64 `json:"log_ratio,omitempty"` // A/B v4: natural log B/A, before direction normalization.
}

// PairedAnalysis is a pure, deterministic analysis result. UnitsN and BlocksN
// count only complete eligible units; TotalUnits preserves exclusion context.
type PairedAnalysis struct {
	Design                 string             `json:"design"`
	Direction              string             `json:"direction"`
	BootstrapMethod        string             `json:"bootstrap_method"`
	BootstrapResamples     int                `json:"bootstrap_resamples"`
	BootstrapSeed          uint64             `json:"bootstrap_seed"`
	ConfidenceLevel        float64            `json:"confidence_level"`
	RegressionThresholdPct *float64           `json:"regression_threshold_pct,omitempty"`
	MinUnits               int                `json:"min_units"`
	TotalUnits             int                `json:"total_units"`
	UnitsN                 int                `json:"units_n"`
	BlocksN                int                `json:"blocks_n"`
	UnitEffects            []PairedUnitEffect `json:"unit_effects"`
	MedianEffectPct        float64            `json:"median_effect_pct,omitempty"`
	CILowPct               float64            `json:"ci_low_pct,omitempty"`
	CIHighPct              float64            `json:"ci_high_pct,omitempty"`
	Status                 string             `json:"status"`
	Decision               string             `json:"decision"`
	Reasons                []string           `json:"reasons"`
}

func (a PairedAnalysis) HasEstimate() bool {
	return a.Status != "invalid" && a.UnitsN >= a.MinUnits && a.MinUnits >= MinimumPairedUnits
}

// Keep the v3 omitempty encoding byte-for-byte, but distinguish a measured
// zero (including a zero endpoint) from an unavailable estimate in v4.
type pairedAnalysisFields PairedAnalysis

func (a PairedAnalysis) MarshalJSON() ([]byte, error) {
	if a.BootstrapMethod != PairedBootstrapMethod || !a.HasEstimate() {
		return json.Marshal(pairedAnalysisFields(a))
	}
	return json.Marshal(struct {
		pairedAnalysisFields
		Median float64 `json:"median_effect_pct"`
		Low    float64 `json:"ci_low_pct"`
		High   float64 `json:"ci_high_pct"`
	}{pairedAnalysisFields(a), a.MedianEffectPct, a.CILowPct, a.CIHighPct})
}

func (a *PairedAnalysis) UnmarshalJSON(content []byte) error {
	var decoded pairedAnalysisFields
	if err := strictjson.ParseRequired(content, &decoded); err != nil {
		return err
	}
	value := PairedAnalysis(decoded)
	if value.BootstrapMethod == PairedBootstrapMethod {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(content, &fields); err != nil {
			return err
		}
		for _, name := range []string{"median_effect_pct", "ci_low_pct", "ci_high_pct"} {
			field, present := fields[name]
			if present != value.HasEstimate() || string(field) == "null" {
				return fmt.Errorf("invalid paired estimate field %s for declared population", name)
			}
		}
	}
	*a = value
	return nil
}

// PairedDiagnostics is the decision-free projection of the shared paired
// calculation. Pointer estimates preserve an observed exact zero while
// keeping unavailable estimates absent from JSON.
type PairedDiagnostics struct {
	AlgorithmVersion   string             `json:"algorithm_version"`
	Design             string             `json:"design"`
	Direction          string             `json:"direction"`
	BootstrapMethod    string             `json:"bootstrap_method"`
	BootstrapResamples int                `json:"bootstrap_resamples"`
	BootstrapSeed      uint64             `json:"bootstrap_seed"`
	ConfidenceLevel    float64            `json:"confidence_level"`
	MinUnits           int                `json:"min_units"`
	TotalUnits         int                `json:"total_units"`
	UnitsN             int                `json:"units_n"`
	BlocksN            int                `json:"blocks_n"`
	UnitEffects        []PairedUnitEffect `json:"unit_effects"`
	MedianEffectPct    *float64           `json:"median_effect_pct,omitempty"`
	CILowPct           *float64           `json:"ci_low_pct,omitempty"`
	CIHighPct          *float64           `json:"ci_high_pct,omitempty"`
	Status             string             `json:"status"`
	Reasons            []string           `json:"reasons"`
}

// AnalyzePaired estimates the median log B/A contrast over complete AB/BA
// units. Only the point estimate and bootstrap endpoints become percentages.
func AnalyzePaired(units []CounterbalanceUnit, options PairedOptions) PairedAnalysis {
	return analyzePaired(units, options, PairedBootstrapMethod, separate)
}

// ReplayPairedV3 reproduces the pooled block-percent median for v3 artifacts.
// It must not be used for new decisions.
func ReplayPairedV3(units []CounterbalanceUnit, options PairedOptions, producerArch string) PairedAnalysis {
	return analyzePaired(units, options, PairedBootstrapMethodV3, historicalMath(producerArch))
}

// ReplayPairedV40 reproduces 4.0.0 log contrasts and bootstrap endpoints
// with the rounding of the writer, never that of the verifying host.
func ReplayPairedV40(units []CounterbalanceUnit, options PairedOptions, producerArch string) PairedAnalysis {
	return analyzePaired(units, options, PairedBootstrapMethod, historicalMath(producerArch))
}

func analyzePaired(units []CounterbalanceUnit, options PairedOptions, method string, arithmetic pairedMath) PairedAnalysis {
	analysis := PairedAnalysis{
		Design:                 pairedDesign,
		Direction:              options.Direction,
		BootstrapMethod:        method,
		BootstrapResamples:     options.BootstrapResamples,
		BootstrapSeed:          options.Seed,
		ConfidenceLevel:        options.ConfidenceLevel,
		RegressionThresholdPct: cloneFloat64(options.RegressionThresholdPct),
		MinUnits:               options.MinUnits,
		TotalUnits:             len(units),
		UnitEffects:            make([]PairedUnitEffect, 0, len(units)),
		Status:                 "invalid",
		Decision:               "invalid",
		Reasons:                []string{},
	}

	analysis.Reasons = append(analysis.Reasons, validatePairedOptions(options)...)
	if len(analysis.Reasons) > 0 {
		return finishPaired(analysis)
	}

	computed := analyzePairedCore(units, diagnosticOptions(options), method, arithmetic)
	analysis.UnitsN = computed.UnitsN
	analysis.BlocksN = computed.BlocksN
	analysis.UnitEffects = computed.UnitEffects
	analysis.Reasons = append(analysis.Reasons, computed.Reasons...)
	switch computed.Status {
	case "invalid":
		return finishPaired(analysis)
	case "incomplete":
		analysis.Status = "inconclusive"
		analysis.Decision = "inconclusive"
		return finishPaired(analysis)
	}

	analysis.MedianEffectPct = *computed.MedianEffectPct
	analysis.CILowPct = *computed.CILowPct
	analysis.CIHighPct = *computed.CIHighPct
	if options.RegressionThresholdPct == nil {
		analysis.Status = "inconclusive"
		analysis.Decision = "inconclusive"
		analysis.Reasons = append(analysis.Reasons, "a predeclared regression threshold is required for a paired comparison gate")
		return finishPaired(analysis)
	}

	if method == PairedBootstrapMethod {
		threshold := *options.RegressionThresholdPct
		adverse, favorable := arithmetic.pairedLogBounds(threshold, options.Direction)
		// Compare before expm1 loses the remaining ratio near total loss.
		// Snap the displayed percent only for a tie on the log scale.
		snap := func(points float64, pct *float64) float64 {
			bound := favorable
			if points < 0 {
				bound = -adverse
			}
			v := benchmarkeffect.SnapBoundary(points, bound)
			if v != 0 && math.Abs(v) == bound {
				*pct = math.Copysign(threshold, v)
			}
			return v
		}
		snap(computed.medianPoints, &analysis.MedianEffectPct)
		low := snap(computed.lowPoints, &analysis.CILowPct)
		high := snap(computed.highPoints, &analysis.CIHighPct)
		analysis.Status, analysis.Decision, analysis.Reasons = decideBetween(low, high, adverse, favorable)
	} else {
		analysis.Status, analysis.Decision, analysis.Reasons = DecideInterval(analysis.CILowPct, analysis.CIHighPct, *options.RegressionThresholdPct)
	}
	return finishPaired(analysis)
}

// A symmetric percent band becomes asymmetric in directed log points.
// For a reduction of 100% or more no positive ratio can cross that side.
func pairedLogBounds(threshold float64, direction string) (float64, float64) {
	return separate.pairedLogBounds(threshold, direction)
}

func (m pairedMath) pairedLogBounds(threshold float64, direction string) (float64, float64) {
	gain := 100 * m.log1p(threshold/100)
	loss := math.Inf(1)
	if threshold < 50 {
		loss = -100 * m.log1p(-threshold/100)
	} else if threshold < 100 {
		loss = -100 * m.log((100-threshold)/100)
	}
	if direction == "lower" {
		return -gain, loss
	}
	return -loss, gain
}

// AnalyzePairedDiagnostics computes the paired population and confidence
// interval without accepting a threshold or producing a decision.
func AnalyzePairedDiagnostics(units []CounterbalanceUnit, options PairedDiagnosticOptions) PairedDiagnostics {
	diagnostics := PairedDiagnostics{
		AlgorithmVersion:   PairedDiagnosticsVersion,
		Design:             pairedDesign,
		Direction:          options.Direction,
		BootstrapMethod:    PairedBootstrapMethodV3,
		BootstrapResamples: options.BootstrapResamples,
		BootstrapSeed:      options.Seed,
		ConfidenceLevel:    options.ConfidenceLevel,
		MinUnits:           options.MinUnits,
		TotalUnits:         len(units),
		UnitEffects:        make([]PairedUnitEffect, 0, len(units)),
		Status:             "invalid",
		Reasons:            []string{},
	}
	diagnostics.Reasons = append(diagnostics.Reasons, validatePairedDiagnosticOptions(options)...)
	if len(diagnostics.Reasons) > 0 {
		return finishPairedDiagnostics(diagnostics)
	}

	computed := analyzePairedCore(units, options, PairedBootstrapMethodV3, nativeDiagnostics)
	diagnostics.UnitsN = computed.UnitsN
	diagnostics.BlocksN = computed.BlocksN
	diagnostics.UnitEffects = computed.UnitEffects
	diagnostics.MedianEffectPct = cloneFloat64(computed.MedianEffectPct)
	diagnostics.CILowPct = cloneFloat64(computed.CILowPct)
	diagnostics.CIHighPct = cloneFloat64(computed.CIHighPct)
	diagnostics.Status = computed.Status
	diagnostics.Reasons = append(diagnostics.Reasons, computed.Reasons...)
	return finishPairedDiagnostics(diagnostics)
}

type pairedComputation struct {
	medianPoints, lowPoints, highPoints float64
	UnitsN                              int
	BlocksN                             int
	UnitEffects                         []PairedUnitEffect
	MedianEffectPct                     *float64
	CILowPct                            *float64
	CIHighPct                           *float64
	Status                              string
	Reasons                             []string
}

func analyzePairedCore(units []CounterbalanceUnit, options PairedDiagnosticOptions, method string, arithmetic pairedMath) pairedComputation {
	computed := pairedComputation{
		UnitEffects: make([]PairedUnitEffect, 0, len(units)),
		Status:      "invalid",
		Reasons:     []string{},
	}
	// A cluster is one order-balanced log contrast in v4 and two adjacent
	// percentage effects in v3. Both draw one index per resampled unit.
	clusterSize := 1
	if method == PairedBootstrapMethodV3 {
		clusterSize = 2
	}
	effects := make([]float64, 0, clusterSize*len(units))
	for index, unit := range units {
		var ab, ba float64
		var abErr, baErr error
		if unit.AB.Valid {
			ab, abErr = pairedBlockEffect(unit.AB, options.Direction, method)
		}
		if unit.BA.Valid {
			ba, baErr = pairedBlockEffect(unit.BA, options.Direction, method)
		}
		if abErr != nil {
			computed.Reasons = append(computed.Reasons, fmt.Sprintf("unit %d AB: %v", index+1, abErr))
		}
		if baErr != nil {
			computed.Reasons = append(computed.Reasons, fmt.Sprintf("unit %d BA: %v", index+1, baErr))
		}
		if abErr != nil || baErr != nil {
			continue
		}

		complete := unit.AB.Valid && unit.BA.Valid
		unitEffect := PairedUnitEffect{
			UnitIndex: index + 1,
			Eligible:  complete,
		}
		if unit.AB.Valid {
			unitEffect.ABEffectPct = pairedFloat64(ab)
		}
		if unit.BA.Valid {
			unitEffect.BAEffectPct = pairedFloat64(ba)
		}
		if complete {
			if method == PairedBootstrapMethodV3 {
				effects = append(effects, ab, ba)
			} else {
				z := arithmetic.logCenter(unit)
				unitEffect.LogRatio = pairedFloat64(z)
				effects = append(effects, z)
			}
		}
		computed.UnitEffects = append(computed.UnitEffects, unitEffect)
	}
	if len(computed.Reasons) > 0 {
		return computed
	}

	computed.UnitsN = len(effects) / clusterSize
	computed.BlocksN = 2 * computed.UnitsN
	if computed.UnitsN < options.MinUnits {
		computed.Status = "incomplete"
		computed.Reasons = append(computed.Reasons, fmt.Sprintf("at least %d complete valid AB/BA units are required; got %d", options.MinUnits, computed.UnitsN))
		if excluded := len(units) - computed.UnitsN; excluded > 0 {
			computed.Reasons = append(computed.Reasons, fmt.Sprintf("%d counterbalance units were excluded because at least one block was invalid", excluded))
		}
		return computed
	}

	median, err := arithmetic.percentile(effects, 0.5)
	if err != nil {
		computed.Reasons = append(computed.Reasons, "paired effect median: "+err.Error())
		return computed
	}
	low, high, err := bootstrapPairedCI(effects, clusterSize, options, arithmetic)
	if err != nil {
		computed.Reasons = append(computed.Reasons, err.Error())
		return computed
	}
	if method == PairedBootstrapMethod {
		computed.medianPoints, computed.lowPoints, computed.highPoints = 100*median, 100*low, 100*high
		if options.Direction == "lower" {
			computed.medianPoints, computed.lowPoints, computed.highPoints = -100*median, -100*high, -100*low
		}
		median, err = arithmetic.percent(median, options.Direction)
		if err != nil {
			computed.Reasons = append(computed.Reasons, "paired effect median: "+err.Error())
			return computed
		}
		low, high, err = arithmetic.interval(low, high, options.Direction)
		if err != nil {
			computed.Reasons = append(computed.Reasons, "paired bootstrap interval: "+err.Error())
			return computed
		}
	}
	computed.MedianEffectPct = pairedFloat64(median)
	computed.CILowPct = pairedFloat64(low)
	computed.CIHighPct = pairedFloat64(high)
	computed.Status = "complete"
	return computed
}

func validatePairedOptions(options PairedOptions) []string {
	reasons := validatePairedDiagnosticOptions(diagnosticOptions(options))
	if threshold := options.RegressionThresholdPct; threshold != nil && (!finitePaired(*threshold) || *threshold < 0) {
		reasons = append(reasons, "regression threshold must be finite and non-negative")
	}
	return reasons
}

func validatePairedDiagnosticOptions(options PairedDiagnosticOptions) []string {
	var reasons []string
	if options.Direction != "higher" && options.Direction != "lower" {
		reasons = append(reasons, "direction must be higher or lower")
	}
	if options.MinUnits < MinimumPairedUnits {
		reasons = append(reasons, fmt.Sprintf("min units must be at least %d", MinimumPairedUnits))
	}
	if options.BootstrapResamples < minimumPairedBootstrapResamples || options.BootstrapResamples > maximumPairedBootstrapResamples {
		reasons = append(reasons, fmt.Sprintf("bootstrap resamples must be between %d and %d", minimumPairedBootstrapResamples, maximumPairedBootstrapResamples))
	}
	if !finitePaired(options.ConfidenceLevel) || options.ConfidenceLevel <= 0.5 || options.ConfidenceLevel >= 1 {
		reasons = append(reasons, "confidence level must be finite and greater than 0.5 and less than 1")
	}
	return reasons
}

func diagnosticOptions(options PairedOptions) PairedDiagnosticOptions {
	return PairedDiagnosticOptions{
		Direction:          options.Direction,
		MinUnits:           options.MinUnits,
		BootstrapResamples: options.BootstrapResamples,
		ConfidenceLevel:    options.ConfidenceLevel,
		Seed:               options.Seed,
	}
}

func pairedBlockEffect(block PairedBlock, direction, method string) (float64, error) {
	if method == PairedBootstrapMethod && (block.Baseline < 0 || block.Candidate < 0) {
		return 0, fmt.Errorf("baseline and candidate must be positive")
	}
	if !finitePaired(block.Baseline) || block.Baseline == 0 {
		return 0, fmt.Errorf("baseline must be finite and non-zero")
	}
	if !finitePaired(block.Candidate) || block.Candidate == 0 {
		return 0, fmt.Errorf("candidate must be finite and non-zero")
	}
	effect := normalizedChange(block.Baseline, block.Candidate, direction)
	if !finitePaired(effect) {
		return 0, fmt.Errorf("normalized effect overflowed finite float64 range")
	}
	return effect, nil
}

func bootstrapPairedCI(effects []float64, clusterSize int, options PairedDiagnosticOptions, arithmetic pairedMath) (float64, float64, error) {
	random := newGenerator(options.Seed)
	statistics := make([]float64, options.BootstrapResamples)
	sample := make([]float64, len(effects))
	units := len(effects) / clusterSize
	for iteration := range statistics {
		for index := range units {
			start := clusterSize * random.intn(units)
			copy(sample[clusterSize*index:], effects[start:start+clusterSize])
		}
		median, err := arithmetic.percentile(sample, 0.5)
		if err != nil {
			return 0, 0, fmt.Errorf("paired bootstrap median: %w", err)
		}
		statistics[iteration] = median
	}

	alpha := 1 - options.ConfidenceLevel
	low, err := arithmetic.percentile(statistics, alpha/2)
	if err != nil {
		return 0, 0, fmt.Errorf("paired bootstrap lower bound: %w", err)
	}
	high, err := arithmetic.percentile(statistics, 1-alpha/2)
	if err != nil {
		return 0, 0, fmt.Errorf("paired bootstrap upper bound: %w", err)
	}
	return low, high, nil
}

func cloneFloat64(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func pairedFloat64(value float64) *float64 { return &value }

func finitePaired(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func finishPaired(analysis PairedAnalysis) PairedAnalysis {
	analysis.Reasons = uniqueSorted(analysis.Reasons)
	if analysis.UnitEffects == nil {
		analysis.UnitEffects = []PairedUnitEffect{}
	}
	if analysis.Reasons == nil {
		analysis.Reasons = []string{}
	}
	return analysis
}

func finishPairedDiagnostics(diagnostics PairedDiagnostics) PairedDiagnostics {
	diagnostics.Reasons = uniqueSorted(diagnostics.Reasons)
	if diagnostics.UnitEffects == nil {
		diagnostics.UnitEffects = []PairedUnitEffect{}
	}
	if diagnostics.Reasons == nil {
		diagnostics.Reasons = []string{}
	}
	return diagnostics
}
