package benchmarkaa

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
)

func TestDeriveDiagnosticsReportsExactZeroEffects(t *testing.T) {
	protocol := aaDiagnosticProtocol()
	blocks := make([]Block, 10)
	for index, order := range benchmarkpaired.FixedOrders(len(blocks)) {
		blocks[index] = aaCompleteBlock(t, index+1, order, 100, 100)
	}

	diagnostics := deriveDiagnostics(protocol, blocks)
	if diagnostics.Status != "complete" || diagnostics.TotalUnits != 5 || diagnostics.UnitsN != 5 || diagnostics.BlocksN != 10 {
		t.Fatalf("unexpected exact-zero diagnostic population: %#v", diagnostics)
	}
	for name, value := range map[string]*float64{
		"median":         diagnostics.MedianEffectPct,
		"ci low":         diagnostics.CILowPct,
		"ci high":        diagnostics.CIHighPct,
		"ci width":       diagnostics.CIWidthPct,
		"dispersion MAD": diagnostics.DispersionMADPct,
		"order effect":   diagnostics.OrderEffectPct,
		"time trend":     diagnostics.TimeTrendPctPerBlock,
	} {
		if value == nil || *value != 0 {
			t.Fatalf("%s did not retain an observed exact zero: %#v", name, value)
		}
	}
	if diagnostics.Missingness.PlannedBlocks != 10 || diagnostics.Missingness.CompleteBlocks != 10 || diagnostics.Missingness.ArmAMissingBlocks != 0 || diagnostics.Missingness.ArmBMissingBlocks != 0 {
		t.Fatalf("complete exact-zero fixture reported missingness: %#v", diagnostics.Missingness)
	}
	encoded, err := json.Marshal(diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\"median_effect_pct\":0", "\"ci_width_pct\":0", "\"dispersion_mad_pct\":0", "\"order_effect_pct\":0", "\"time_trend_pct_per_block\":0"} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("exact-zero diagnostic %q was omitted: %s", want, encoded)
		}
	}
}

func TestDeriveDiagnosticsReportsKnownOrderContrast(t *testing.T) {
	protocol := aaDiagnosticProtocol()
	blocks := make([]Block, 10)
	for index, order := range benchmarkpaired.FixedOrders(len(blocks)) {
		armB := 150.0
		if order == benchmarkpaired.OrderBA {
			armB = 50
		}
		blocks[index] = aaCompleteBlock(t, index+1, order, 100, armB)
	}

	diagnostics := deriveDiagnostics(protocol, blocks)
	if diagnostics.Status != "complete" || diagnostics.OrderEffectPct == nil || *diagnostics.OrderEffectPct != 100 {
		t.Fatalf("known AB-minus-BA order contrast was not recovered: %#v", diagnostics)
	}
	if diagnostics.MedianEffectPct == nil || *diagnostics.MedianEffectPct != 0 || diagnostics.DispersionMADPct == nil || *diagnostics.DispersionMADPct != 50 {
		t.Fatalf("opposing order effects changed the expected center/dispersion: %#v", diagnostics)
	}
}

func TestDeriveDiagnosticsReportsSharedSecularDrift(t *testing.T) {
	protocol := aaDiagnosticProtocol()
	blocks := make([]Block, 10)
	for index, order := range benchmarkpaired.FixedOrders(len(blocks)) {
		center := 100 + 10*float64(index+1)
		blocks[index] = aaCompleteBlock(t, index+1, order, center, center)
	}

	diagnostics := deriveDiagnostics(protocol, blocks)
	wantTrend := 100 * 10.0 / 155.0
	if diagnostics.Status != "complete" || diagnostics.TimeTrendPctPerBlock == nil || !aaFloatClose(*diagnostics.TimeTrendPctPerBlock, wantTrend) {
		t.Fatalf("shared secular drift was not recovered: got=%#v want=%g", diagnostics.TimeTrendPctPerBlock, wantTrend)
	}
	if diagnostics.MedianEffectPct == nil || *diagnostics.MedianEffectPct != 0 || diagnostics.OrderEffectPct == nil || *diagnostics.OrderEffectPct != 0 {
		t.Fatalf("shared drift was misreported as an arm or order effect: %#v", diagnostics)
	}
}

func TestDeriveDiagnosticsAvoidsOverflowAtFiniteValueLimit(t *testing.T) {
	protocol := aaDiagnosticProtocol()
	blocks := make([]Block, 10)
	for index, order := range benchmarkpaired.FixedOrders(len(blocks)) {
		blocks[index] = aaCompleteBlock(t, index+1, order, math.MaxFloat64, math.MaxFloat64)
	}

	diagnostics := deriveDiagnostics(protocol, blocks)
	if diagnostics.Status != "complete" || diagnostics.TimeTrendPctPerBlock == nil || *diagnostics.TimeTrendPctPerBlock != 0 {
		t.Fatalf("finite high-magnitude observations lost complete time-trend diagnostics: %#v", diagnostics)
	}
}

func TestDeriveMissingnessSeparatesRoleAndPosition(t *testing.T) {
	value := 100.0
	blocks := []Block{
		{Number: 1, PlannedOrder: benchmarkpaired.OrderAB, ArmBValue: &value},
		{Number: 2, PlannedOrder: benchmarkpaired.OrderBA, ArmBValue: &value},
		{Number: 3, PlannedOrder: benchmarkpaired.OrderAB, ArmBValue: &value},
		{Number: 4, PlannedOrder: benchmarkpaired.OrderBA, ArmAValue: &value},
	}

	missing := deriveMissingness(blocks)
	if missing.PlannedBlocks != 4 || missing.CompleteBlocks != 0 || missing.ArmAMissingBlocks != 3 || missing.ArmBMissingBlocks != 1 || missing.FirstMissingBlocks != 3 || missing.SecondMissingBlocks != 1 || missing.BothMissingBlocks != 0 || missing.ABIncompleteBlocks != 2 || missing.BAIncompleteBlocks != 2 {
		t.Fatalf("unexpected missingness counts: %#v", missing)
	}
	if missing.ArmAMissingRate != 0.75 || missing.ArmBMissingRate != 0.25 || missing.FirstMissingRate != 0.75 || missing.SecondMissingRate != 0.25 || missing.RoleAsymmetryRate != 0.5 || missing.PositionAsymmetryRate != 0.5 {
		t.Fatalf("unexpected role/position missingness rates: %#v", missing)
	}
}

func TestDeriveDiagnosticsDistinguishesPartialAndUnavailable(t *testing.T) {
	protocol := aaDiagnosticProtocol()
	complete := make([]Block, 10)
	for index, order := range benchmarkpaired.FixedOrders(len(complete)) {
		complete[index] = aaCompleteBlock(t, index+1, order, 100, 100)
	}

	partialBlocks := append([]Block(nil), complete...)
	partialBlocks[0].Status = "incomplete"
	partialBlocks[0].ArmAValue = nil
	partialBlocks[0].EffectPct = nil
	partial := deriveDiagnostics(protocol, partialBlocks)
	if partial.Status != "partial" || partial.UnitsN != 4 || partial.BlocksN != 8 || partial.Missingness.ArmAMissingBlocks != 1 || !aaReasonContains(partial.Reasons, "at least 5 complete") {
		t.Fatalf("incomplete unit did not produce partial diagnostics: %#v", partial)
	}

	invalidBlocks := append([]Block(nil), complete...)
	zero := 0.0
	invalidBlocks[0].ArmAValue = &zero
	unavailable := deriveDiagnostics(protocol, invalidBlocks)
	if unavailable.Status != "unavailable" || !aaReasonContains(unavailable.Reasons, "baseline must be finite and non-zero") {
		t.Fatalf("malformed primary observation did not make diagnostics unavailable: %#v", unavailable)
	}
}

func TestResultJSONContainsNoCausalOutcomeFields(t *testing.T) {
	result := Result{
		SchemaVersion:    RunSchemaVersion,
		ArtifactType:     RunArtifactType,
		SchedulerVersion: SchedulerVersion,
		RunID:            "aa-json-contract",
		RunDir:           ".",
		Blocks:           []Block{},
		EffectiveSettings: EffectiveSettingsAssessment{
			Status: "verified-equal", Names: []string{"shared_buffers"}, EffectiveDifferences: []string{}, Reasons: []string{},
		},
		Diagnostics: Diagnostics{
			AlgorithmVersion: DiagnosticsVersion,
			Status:           "complete",
			Reasons:          []string{},
		},
		Status:     "completed",
		Conclusion: DiagnosticConclusion,
		Reasons:    []string{},
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	forbiddenKeys := map[string]struct{}{
		"decision": {}, "verdict": {}, "outcome": {}, "performance_verdict": {},
		"regression_threshold_pct": {}, "threshold_pct": {}, "causal_outcome": {},
	}
	forbiddenValues := map[string]struct{}{
		"improved": {}, "regressed": {}, "equivalent-within-threshold": {}, "go": {}, "no-go": {},
	}
	aaAssertNoOutcomeLanguage(t, decoded, forbiddenKeys, forbiddenValues)
	if !strings.Contains(string(encoded), `"conclusion":"diagnostic-only"`) {
		t.Fatalf("A/A result did not retain its diagnostic-only conclusion: %s", encoded)
	}
}

func aaDiagnosticProtocol() Protocol {
	return Protocol{
		Direction:     "higher",
		MinValidUnits: 5,
		Analysis: AnalysisProtocol{
			AlgorithmVersion:   DiagnosticsVersion,
			BootstrapMethod:    diagnosticBootstrapMethod,
			BootstrapResamples: 1000,
			ConfidenceLevel:    0.95,
			Seed:               42,
			DispersionMethod:   diagnosticDispersionMethod,
			OrderEffectMethod:  diagnosticOrderEffectMethod,
			TimeTrendMethod:    diagnosticTimeTrendMethod,
		},
	}
}

func aaCompleteBlock(t *testing.T, number int, order string, armA, armB float64) Block {
	t.Helper()
	effect, err := normalizedEffect(armA, armB, "higher")
	if err != nil {
		t.Fatal(err)
	}
	return Block{
		Number:       number,
		Unit:         (number-1)/2 + 1,
		PlannedOrder: order,
		Status:       "complete",
		Reasons:      []string{},
		ArmAValue:    &armA,
		ArmBValue:    &armB,
		EffectPct:    &effect,
	}
}

func aaFloatClose(got, want float64) bool {
	return math.Abs(got-want) <= 1e-12*math.Max(1, math.Abs(want))
}

func aaReasonContains(reasons []string, want string) bool {
	for _, reason := range reasons {
		if strings.Contains(reason, want) {
			return true
		}
	}
	return false
}

func aaAssertNoOutcomeLanguage(t *testing.T, value any, forbiddenKeys, forbiddenValues map[string]struct{}) {
	t.Helper()
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if _, forbidden := forbiddenKeys[strings.ToLower(key)]; forbidden {
				t.Fatalf("A/A result contains causal outcome field %q", key)
			}
			aaAssertNoOutcomeLanguage(t, child, forbiddenKeys, forbiddenValues)
		}
	case []any:
		for _, child := range typed {
			aaAssertNoOutcomeLanguage(t, child, forbiddenKeys, forbiddenValues)
		}
	case string:
		if _, forbidden := forbiddenValues[strings.ToLower(typed)]; forbidden {
			t.Fatalf("A/A result contains causal outcome value %q", typed)
		}
	}
}
