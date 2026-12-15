package benchmarkdesign

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

func testV2Design(t *testing.T) DesignV2 {
	t.Helper()
	profile := testNoiseProfile(t, -.2, -.1, 0, .1, .2)
	data, err := marshalJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	o := testDesignOptionsV2("student-t-design")
	d, err := deriveDesignV2(o.DesignID, profile, data, o)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestV2VersionDispatchIsClosedAndRoundTrips(t *testing.T) {
	v2 := testV2Design(t)
	profile := testNoiseProfile(t, -.2, -.1, 0, .1, .2)
	data, _ := marshalJSON(profile)
	v1, err := deriveDesign("legacy", profile, data, testDesignOptions("legacy"))
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []DesignDocument{{V1: &v1}, {V2: &v2}} {
		data, err := marshalJSON(doc)
		if err != nil {
			t.Fatal(err)
		}
		var decoded DesignDocument
		if err := strictjson.ParseRequired(data, &decoded); err != nil {
			t.Fatal(err)
		}
		again, err := marshalJSON(decoded)
		if err != nil || !bytes.Equal(data, again) || !reflect.DeepEqual(doc, decoded) {
			t.Fatal("versioned JSON failed exact roundtrip")
		}
		if err := decoded.validate(); err != nil {
			t.Fatal(err)
		}
		_, requireErr := decoded.RequireV2()
		if (doc.V1 != nil) != (requireErr != nil) {
			t.Fatal("legacy read validity became current-method eligibility")
		}
	}
	for _, doc := range []DesignDocument{{}, {V1: &v1, V2: &v2}} {
		if _, err := json.Marshal(doc); err == nil {
			t.Fatal("ambiguous union marshaled")
		}
		if err := doc.validate(); err == nil {
			t.Fatal("ambiguous union validated")
		}
	}
	for _, mutation := range []func(DesignV2) DesignV2{
		func(d DesignV2) DesignV2 { d.SchemaVersion = DesignSchemaVersion; return d },
		func(d DesignV2) DesignV2 { d.SchemaVersion = "pgworkbench.benchmark-design/v3"; return d },
		func(d DesignV2) DesignV2 { d.SchemaVersion = ""; return d },
	} {
		data, _ := json.Marshal(mutation(v2))
		var d DesignDocument
		if err := strictjson.ParseRequired(data, &d); err == nil {
			t.Fatal("unsupported or downgraded document parsed")
		}
	}
	data, _ = json.Marshal(v2)
	duplicate := bytes.Replace(data, []byte(`"schema_version":`), []byte(`"schema_version":"pgworkbench.benchmark-design/v1","schema_version":`), 1)
	var doc DesignDocument
	if err := strictjson.ParseRequired(duplicate, &doc); err == nil {
		t.Fatal("duplicate version field bypassed dispatch")
	}
}

func TestV2EveryTypedFieldIsRequiredAndClosed(t *testing.T) {
	d := testV2Design(t)
	data, _ := json.Marshal(d)
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Validate("benchmark-design-v2.schema.json", root); err != nil {
		t.Fatal(err)
	}
	assertRejected := func(label string) {
		t.Helper()
		encoded, err := json.Marshal(root)
		if err != nil {
			t.Fatal(err)
		}
		var parsed DesignDocument
		if err := strictjson.ParseRequired(encoded, &parsed); err == nil {
			t.Errorf("strict parser accepted %s", label)
		}
		if err := registry.ValidateJSON("benchmark-design-v2.schema.json", encoded); err == nil {
			t.Errorf("schema accepted %s", label)
		}
	}
	var walk func(any, string)
	walk = func(node any, path string) {
		switch obj := node.(type) {
		case map[string]any:
			obj["unexpected"] = true
			assertRejected(path + ".unexpected")
			delete(obj, "unexpected")
			for key, value := range obj {
				delete(obj, key)
				assertRejected("missing " + path + "." + key)
				obj[key] = nil
				assertRejected("null " + path + "." + key)
				obj[key] = value
				walk(value, path+"."+key)
			}
		case []any:
			for _, value := range obj {
				walk(value, path+"[]")
			}
		}
	}
	walk(root, "design")
}

func TestV2RedigestedDerivedValuesCannotChangeMethod(t *testing.T) {
	for name, mutate := range map[string]func(*DesignV2){
		"analysis statistic":  func(d *DesignV2) { d.Analysis.Method = AnalysisMethod },
		"analysis tail":       func(d *DesignV2) { d.Analysis.RegressionCriterion = "lower-ci-above-threshold" },
		"analysis confidence": func(d *DesignV2) { d.Analysis.ConfidenceLevel = .9 },
		"mean estimand":       func(d *DesignV2) { d.Analysis.Estimand = "median" },
		"sigma source":        func(d *DesignV2) { d.SampleSize.Noise.Method = NoiseScaleMethod },
		"sigma bound":         func(d *DesignV2) { d.SampleSize.Noise.UpperBoundPct *= 2 },
		"sigma coverage":      func(d *DesignV2) { d.SampleSize.Noise.UpperBoundCoverage = .9 },
		"quantile":            func(d *DesignV2) { d.SampleSize.Noise.ChiSquareLowerQuantile++ },
		"assumption":          func(d *DesignV2) { d.SampleSize.AssumptionsAcknowledged = false },
		"margin":              func(d *DesignV2) { d.SampleSize.NumericalPowerMargin = 0 },
		"power":               func(d *DesignV2) { d.SampleSize.Candidates[0].PlanningPower = 1 },
		"t critical":          func(d *DesignV2) { d.SampleSize.Candidates[0].CriticalT = 1.96 },
		"degrees of freedom":  func(d *DesignV2) { d.SampleSize.Candidates[0].DegreesOfFreedom++ },
		"empty candidates":    func(d *DesignV2) { d.SampleSize.Candidates = nil },
		"fixed units":         func(d *DesignV2) { d.SampleSize.FixedUnits++ },
		"reuse":               func(d *DesignV2) { d.CalibrationOutcomeReuseAllowed = true },
		"extend":              func(d *DesignV2) { d.PostObservationExtensionAllowed = true },
	} {
		t.Run(name, func(t *testing.T) {
			d := testV2Design(t)
			mutate(&d)
			d.Digest, _ = designDigestV2(d)
			if err := validateDesignV2(d); err == nil {
				t.Fatal("redigested semantic tampering passed")
			}
		})
	}
}

func TestV2OptionsFailClosed(t *testing.T) {
	for name, mutate := range map[string]func(*Options){
		"unacknowledged model": func(o *Options) { o.AssumeIndependentNormalCenters = false },
		"bootstrap":            func(o *Options) { o.BootstrapResamples = 1000 },
		"analysis seed":        func(o *Options) { o.AnalysisSeed = 1 },
		"confidence below":     func(o *Options) { o.ConfidenceLevel = math.Nextafter(.8, 0) },
		"confidence above":     func(o *Options) { o.ConfidenceLevel = math.Nextafter(.99, 1) },
		"power below":          func(o *Options) { o.PowerTarget = math.Nextafter(.5, 0) },
		"power above":          func(o *Options) { o.PowerTarget = math.Nextafter(.99, 1) },
		"nan":                  func(o *Options) { o.MinimumNoiseScalePct = math.NaN() },
		"infinity":             func(o *Options) { o.MinimumDetectableEffectPct = math.Inf(1) },
		"negative threshold":   func(o *Options) { o.PracticalRegressionThresholdPct = -1 },
		"zero separation":      func(o *Options) { o.MinimumDetectableEffectPct = o.PracticalRegressionThresholdPct },
		"unsafe seed":          func(o *Options) { o.RandomizationSeed = maxJSONSafeInteger + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			o := testDesignOptionsV2("invalid")
			mutate(&o)
			if _, err := deriveSampleSizeV2(1, 5, o); err == nil {
				t.Fatal("invalid option accepted")
			}
		})
	}
	o := testDesignOptionsV2("zero")
	o.MinimumNoiseScalePct = 0
	if _, err := deriveSampleSizeV2(0, 5, o); err == nil || !strings.Contains(err.Error(), "positive minimum") {
		t.Fatalf("zero scale result: %v", err)
	}
}
