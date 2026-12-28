package benchmarkdesign

import (
	"encoding/json"
	"math"
	"path/filepath"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

func TestLegacyV2DesignBytes(t *testing.T) {
	profile := testNoiseProfile(t, -.2, -.1, 0, .1, .2)
	design := testV2Design(t)
	doc := DesignDocument{V2: &design}
	encoded, err := marshalJSON(doc)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.DigestBytes(encoded) != "sha256:e1877dc18926fe75fd2ca560dab99287b0f6b4e5263bbfbe30966383a09e7758" ||
		evidence.DigestBytes(summaryDocumentBytes(profile, doc)) != "sha256:c10aac0774d0af9960b30cc47ca4840f60142692389e7feaac637927e8b11af6" {
		t.Fatal("legacy v2 design or summary bytes changed")
	}
	var decoded DesignDocument
	if err := strictjson.ParseRequired(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, err := decoded.RequireStudy(); err != nil {
		t.Fatal(err)
	}
}

// Use a changing multiplier for the second position, alternating which
// order is run first. A/A block percent fields are deliberately absent.
func logCalibrationBlocks(logPoints ...float64) []benchmarkaa.Block {
	var blocks []benchmarkaa.Block
	for i, center := range logPoints {
		factor := float64(i + 2)
		ratio := math.Exp(center / 100)
		block := func(order string, a, b float64) benchmarkaa.Block {
			return benchmarkaa.Block{Unit: i + 1, PlannedOrder: order, Status: "complete", ArmAValue: &a, ArmBValue: &b}
		}
		ab, ba := block("AB", 1, ratio*factor), block("BA", factor, ratio)
		if i%2 == 1 {
			ab, ba = ba, ab
		}
		blocks = append(blocks, ab, ba)
	}
	return blocks
}

func TestLogCalibrationAndInferenceShareDirectedCenters(t *testing.T) {
	blocks := logCalibrationBlocks(-1, 0, 1, 2, 3)
	for direction, sign := range map[string]float64{"higher": 1, "lower": -1} {
		units, err := deriveLogUnits(blocks, direction)
		if err != nil {
			t.Fatal(err)
		}
		for i, unit := range units {
			assertClose(t, "center", unit.CenterLogPoints, sign*float64(i-1))
		}
		estimate, err := deriveLogEstimate(units, direction)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := AnalyzeLogUnitCenters(units, direction, .95)
		if err != nil {
			t.Fatal(err)
		}
		if actual.MeanLogPoints != estimate.MeanLogPoints || actual.SampleStddevLogPoints != estimate.SampleStddevLogPoints {
			t.Fatal("study and calibration statistics diverged")
		}
		assertClose(t, "mean", actual.MeanLogPoints, sign)
		assertClose(t, "SD", actual.SampleStddevLogPoints, math.Sqrt(2.5))
		assertClose(t, "SE", actual.SELogPoints, math.Sqrt(.5))
		const critical = 2.7764451051977987
		assertReferenceNear(t, "lower endpoint", actual.CILowLogPoints, sign-critical*math.Sqrt(.5), 2e-10)
		assertReferenceNear(t, "upper endpoint", actual.CIHighLogPoints, sign+critical*math.Sqrt(.5), 2e-10)
		units[0].CenterLogPoints++
		if _, err := AnalyzeLogUnitCenters(units, direction, .95); err == nil {
			t.Fatal("accepted altered center")
		}
	}
	for _, bad := range []float64{0, -1, math.Inf(1), math.NaN()} {
		blocks[0].ArmBValue = &bad
		if _, err := deriveLogUnits(blocks, "higher"); err == nil {
			t.Fatalf("accepted raw observation %g", bad)
		}
	}
	for _, value := range []float64{0, 3, 100 * math.Log(1.01)} {
		units, err := deriveLogUnits(logCalibrationBlocks(value, value, value, value, value), "higher")
		if err != nil {
			t.Fatal(err)
		}
		estimate, err := deriveLogEstimate(units, "higher")
		if err != nil || estimate.SampleStddevLogPoints != 0 {
			t.Fatalf("constant effect produced measurable noise: %+v, %v", estimate, err)
		}
		o := testDesignOptionsV2("precision-floor")
		o.MinimumNoiseScalePct = 0
		if _, err := deriveStudySampleSize(DesignSchemaVersionV3, "higher", estimate.SampleStddevLogPoints, len(units), o); err == nil {
			t.Fatal("cancellation residue substituted for a declared noise floor")
		}
		if _, err := AnalyzeLogUnitCenters(units, "higher", .95); err == nil {
			t.Fatal("accepted constant effect or cancellation noise")
		}
	}
}

func TestLogPowerMatchesIndependentNoncentralTReference(t *testing.T) {
	// With the practical threshold at 10%, the distance between adverse
	// ratios .72 and .90 (or 1.32 and 1.10) equals a 20% adverse noise floor.
	// Standardized log separation is 1, not .9 or 1.1 from percent subtraction.
	reference := readIndependentReference(t)
	for direction, mde := range map[string]float64{"higher": 28, "lower": 32} {
		o := independentDesignOptions(.95, .8, mde)
		o.PracticalRegressionThresholdPct = 10
		o.MinimumNoiseScalePct = 20
		plan, err := deriveStudySampleSize(DesignSchemaVersionV3, direction, 0, 5, o)
		if err != nil {
			t.Fatal(err)
		}
		if plan.FixedUnits != 10 || plan.Noise.Log == nil {
			t.Fatalf("unexpected %s plan: %+v", direction, plan)
		}
		noise := plan.Noise.Log
		floor := -100 * math.Log(.8)
		if direction == "lower" {
			floor = 100 * math.Log(1.2)
		}
		assertClose(t, "planning sigma", noise.PlanningSigmaLogPoints, floor)
		assertClose(t, "separation", noise.BoundarySeparationLogPoints, floor)
		checked := 0
		for _, row := range reference.Powers {
			if row[1] != .95 || row[2] != 1 || row[0] > 10 {
				continue
			}
			candidate := plan.Candidates[int(row[0])-5]
			assertReferenceNear(t, "noncentrality", candidate.Noncentrality, math.Sqrt(row[0]), 1e-10)
			assertReferenceNear(t, "power", candidate.PlanningPower, row[3]-PowerNumericalMarginV2, 1.1e-10)
			checked++
		}
		if checked != len(plan.Candidates) {
			t.Fatalf("checked %d out of %d candidate powers", checked, len(plan.Candidates))
		}
	}
}

func TestLogPlanningDispatchAndRederivation(t *testing.T) {
	profile := testNoiseProfile(t, 0, 0, 0, 0, 0)
	profile.SchemaVersion, profile.EstimatorVersion = NoiseProfileSchemaVersionV2, NoiseEstimatorVersionV2
	profile.Units, profile.Estimate = nil, NoiseEstimate{}
	var err error
	profile.LogUnits, err = deriveLogUnits(logCalibrationBlocks(-1, -.5, 0, .5, 1), "higher")
	if err != nil {
		t.Fatal(err)
	}
	profile.LogEstimate, err = deriveLogEstimate(profile.LogUnits, "higher")
	if err != nil {
		t.Fatal(err)
	}
	profile.Digest, err = profileDigest(profile)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := marshalJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	o := testDesignOptionsV2("log-study")
	if _, err := deriveStudyDesign(DesignSchemaVersionV2, profile, encoded, o); err == nil {
		t.Fatal("v2 accepted v3 calibration scale")
	}
	d, err := deriveStudyDesign(DesignSchemaVersionV3, profile, encoded, o)
	if err != nil {
		t.Fatal(err)
	}
	doc := DesignDocument{V2: &d}
	if _, err := doc.RequireV2(); err == nil {
		t.Fatal("v3 accepted as v2")
	}
	if _, err := doc.RequireStudy(); err != nil {
		t.Fatal(err)
	}
	noise := d.SampleSize.Noise.Log
	if noise.SampleStddevLogPoints != profile.LogEstimate.SampleStddevLogPoints || noise.PlanningSigmaLogPoints != noise.UpperBoundLogPoints {
		t.Fatal("observed SD did not drive planning sigma")
	}
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	validateDesignSchemaValue(t, registry, "benchmark-noise-profile-v2.schema.json", profile)
	validateDesignSchemaValue(t, registry, "benchmark-design-v3.schema.json", doc)
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if registry.ValidateJSON("benchmark-design-v2.schema.json", data) == nil || registry.ValidateJSON("benchmark-noise-profile.schema.json", encoded) == nil {
		t.Fatal("legacy schema accepted log artifacts")
	}
	for name, mutate := range map[string]func(*DesignV2){
		"threshold":  func(d *DesignV2) { d.SampleSize.Noise.Log.PracticalRegressionThresholdLogPoints++ },
		"floor":      func(d *DesignV2) { d.SampleSize.Noise.Log.MinimumNoiseScaleLogPoints++ },
		"separation": func(d *DesignV2) { d.SampleSize.Noise.Log.BoundarySeparationLogPoints = d.Effect.BoundarySeparationPct },
		"method":     func(d *DesignV2) { d.Analysis.Method = AnalysisMethodV2 },
		"normality":  func(d *DesignV2) { d.SampleSize.PlanningAssumption = PlanningAssumptionV2 },
		"direction":  func(d *DesignV2) { d.Population.Direction = "lower" },
	} {
		t.Run(name, func(t *testing.T) {
			var altered DesignDocument
			if err := strictjson.ParseRequired(data, &altered); err != nil {
				t.Fatal(err)
			}
			mutate(altered.V2)
			altered.V2.Digest, err = designDigestV2(*altered.V2)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := altered.RequireStudy(); err == nil {
				t.Fatal("redigested tamper accepted")
			}
		})
	}
}

func TestPlanningRejectsUnmeasurableSigma(t *testing.T) {
	o := independentDesignOptions(.95, .8, 1e-14)
	o.MinimumNoiseScalePct = 1e-14
	o.PracticalRegressionThresholdPct = 0
	for _, direction := range []string{"higher", "lower"} {
		p, err := deriveStudySampleSize(DesignSchemaVersionV3, direction, 0, 5, o)
		if err == nil {
			t.Errorf("%s: selected %d units at a sigma that analysis treats as zero", direction, p.FixedUnits)
		}
	}
}

func TestLogPlanningRejectsUnrepresentableTargets(t *testing.T) {
	for _, bad := range []float64{100, 101, math.MaxFloat64, math.SmallestNonzeroFloat64} {
		o := independentDesignOptions(.95, .8, bad)
		if _, err := deriveStudySampleSize(DesignSchemaVersionV3, "higher", 0, 5, o); err == nil {
			t.Fatalf("accepted impossible MDE %g", bad)
		}
		o.MinimumDetectableEffectPct = 5
		o.MinimumNoiseScalePct = bad
		if _, err := deriveStudySampleSize(DesignSchemaVersionV3, "higher", 1, 5, o); err == nil {
			t.Fatalf("accepted impossible floor %g", bad)
		}
	}
	o := independentDesignOptions(.95, .8, 150)
	if _, err := deriveStudySampleSize(DesignSchemaVersionV3, "lower", 1, 5, o); err != nil {
		t.Fatalf("latency increase above 100%% must be valid: %v", err)
	}
}

func TestLogPlanningUsesBothPercentBoundaries(t *testing.T) {
	// Independent noncentral-t integration at d = abs(log(r_mde/r_t)) / .02.
	// The reported planning lower bound subtracts a numerical safety margin.
	for _, tc := range []struct {
		direction   string
		floor, gap  float64
		units       int
		prev, power float64
	}{
		{"higher", -100 * math.Expm1(-.02), 2.083408690284, 10, .7811986329, .8336239299},
		{"lower", 100 * math.Expm1(.02), 1.923136192789, 11, .7721275034, .8191846215},
	} {
		o := independentDesignOptions(.95, .8, 5)
		o.PracticalRegressionThresholdPct = 3
		o.MinimumNoiseScalePct = tc.floor
		p, err := deriveStudySampleSize(DesignSchemaVersionV3, tc.direction, 0, 5, o)
		if err != nil {
			t.Fatal(err)
		}
		if p.FixedUnits != tc.units || p.Noise.Log == nil || len(p.Candidates) < 2 {
			t.Fatalf("%s: %+v", tc.direction, p)
		}
		assertReferenceNear(t, "gap", p.Noise.Log.BoundarySeparationLogPoints, tc.gap, 1e-11)
		assertReferenceNear(t, "previous power", p.Candidates[len(p.Candidates)-2].PlanningPower, tc.prev-PowerNumericalMarginV2, 2e-10)
		assertReferenceNear(t, "power", p.Candidates[len(p.Candidates)-1].PlanningPower, tc.power-PowerNumericalMarginV2, 2e-10)
	}
}
