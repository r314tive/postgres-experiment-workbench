package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
)

func TestParseBenchmarkDesignCreateArgsBindsCompleteContract(t *testing.T) {
	options, inputs, err := parseBenchmarkDesignCreateArgs([]string{
		"--json",
		"--design-id", "design-contract",
		"--minimum-detectable-effect-pct", "5",
		"--practical-regression-threshold-pct", "2",
		"--confidence", "0.95",
		"--power", "0.8",
		"--bootstrap-resamples", "2000",
		"--analysis-seed", "0",
		"--randomization-seed", "9007199254740991",
		"--minimum-noise-scale-pct", "0.25",
		"aa-calibration",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !options.JSON || options.Design.DesignID != "design-contract" ||
		options.Design.MinimumDetectableEffectPct != 5 ||
		options.Design.PracticalRegressionThresholdPct != 2 ||
		options.Design.ConfidenceLevel != 0.95 || options.Design.PowerTarget != 0.8 ||
		options.Design.BootstrapResamples != 2000 || options.Design.AnalysisSeed != 0 ||
		options.Design.RandomizationSeed != 9_007_199_254_740_991 ||
		options.Design.MinimumNoiseScalePct != 0.25 {
		t.Fatalf("unexpected benchmark-design options: %#v", options)
	}
	if len(inputs) != 1 || inputs[0] != "aa-calibration" {
		t.Fatalf("unexpected benchmark-design inputs: %#v", inputs)
	}
}

func TestParseBenchmarkDesignCreateArgsRequiresExplicitZeroValuedOptions(t *testing.T) {
	complete := []string{
		"--design-id", "design-zero-contract",
		"--minimum-detectable-effect-pct", "1",
		"--practical-regression-threshold-pct", "0",
		"--confidence", "0.95",
		"--power", "0.8",
		"--bootstrap-resamples", "1000",
		"--analysis-seed", "0",
		"--randomization-seed", "0",
		"aa-calibration",
	}
	options, inputs, err := parseBenchmarkDesignCreateArgs(complete)
	if err != nil {
		t.Fatal(err)
	}
	if options.Design.PracticalRegressionThresholdPct != 0 || options.Design.AnalysisSeed != 0 || options.Design.RandomizationSeed != 0 || len(inputs) != 1 {
		t.Fatalf("explicit zero values were not retained: options=%#v inputs=%#v", options, inputs)
	}

	for _, missing := range []string{"--practical-regression-threshold-pct", "--analysis-seed", "--randomization-seed"} {
		t.Run(missing, func(t *testing.T) {
			args := removeBenchmarkDesignOption(complete, missing)
			_, _, err := parseBenchmarkDesignCreateArgs(args)
			if err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("missing %s: error=%v", missing, err)
			}
		})
	}
}

func TestParseBenchmarkDesignCreateArgsRejectsAmbiguousOrUnsafeOptions(t *testing.T) {
	base := []string{
		"--design-id", "design-contract",
		"--minimum-detectable-effect-pct", "5",
		"--practical-regression-threshold-pct", "2",
		"--confidence", "0.95",
		"--power", "0.8",
		"--bootstrap-resamples", "2000",
		"--analysis-seed", "1",
		"--randomization-seed", "2",
		"aa-calibration",
	}
	tests := []struct {
		args []string
		want string
	}{
		{append(append([]string{}, base...), "--confidence", "0.9"), "duplicate option"},
		{append(append([]string{}, base...), "--fixed-units", "5"), "unknown option"},
		{replaceBenchmarkDesignOption(base, "--design-id", "../escape"), "invalid benchmark design id"},
		{replaceBenchmarkDesignOption(base, "--minimum-detectable-effect-pct", "2"), "must be greater"},
		{replaceBenchmarkDesignOption(base, "--minimum-detectable-effect-pct", "NaN"), "finite positive"},
		{replaceBenchmarkDesignOption(base, "--practical-regression-threshold-pct", "-1"), "finite non-negative"},
		{replaceBenchmarkDesignOption(base, "--confidence", "1"), "less than 1"},
		{replaceBenchmarkDesignOption(base, "--power", "Inf"), "must be finite"},
		{replaceBenchmarkDesignOption(base, "--bootstrap-resamples", "999"), "between 1000"},
		{replaceBenchmarkDesignOption(base, "--analysis-seed", "9007199254740992"), "JSON-safe"},
		{append(append([]string{}, base...), "--minimum-noise-scale-pct", "-0.1"), "finite non-negative"},
	}
	for _, test := range tests {
		if _, _, err := parseBenchmarkDesignCreateArgs(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args=%#v: error=%v, want %q", test.args, err, test.want)
		}
	}
}

func TestParseBenchmarkDesignStandaloneArgsAreStrict(t *testing.T) {
	jsonOutput, inputs, err := parseBenchmarkDesignShowArgs([]string{"--json", "--", "-design"})
	if err != nil || !jsonOutput || len(inputs) != 1 || inputs[0] != "-design" {
		t.Fatalf("show parse: json=%t inputs=%#v err=%v", jsonOutput, inputs, err)
	}
	jsonOutput, bundle, inputs, err := parseBenchmarkDesignVerifyArgs([]string{"--json", "--bundle", "--", "-design"})
	if err != nil || !jsonOutput || !bundle || len(inputs) != 1 || inputs[0] != "-design" {
		t.Fatalf("verify parse: json=%t bundle=%t inputs=%#v err=%v", jsonOutput, bundle, inputs, err)
	}
	for _, test := range []struct {
		parse func([]string) error
		args  []string
		want  string
	}{
		{func(args []string) error { _, _, err := parseBenchmarkDesignShowArgs(args); return err }, []string{"--json", "--json"}, "duplicate"},
		{func(args []string) error { _, _, err := parseBenchmarkDesignShowArgs(args); return err }, []string{"--bundle"}, "unknown"},
		{func(args []string) error { _, _, _, err := parseBenchmarkDesignVerifyArgs(args); return err }, []string{"--bundle", "--bundle"}, "duplicate"},
		{func(args []string) error { _, _, _, err := parseBenchmarkDesignVerifyArgs(args); return err }, []string{"--publish"}, "unknown"},
	} {
		if err := test.parse(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args=%#v: error=%v, want %q", test.args, err, test.want)
		}
	}
}

func TestBenchmarkDesignRenderers(t *testing.T) {
	result := benchmarkDesignRenderFixture()
	var plain bytes.Buffer
	if err := renderBenchmarkDesign(&plain, false, result); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Benchmark design: design-render", "Calibration: aa-render", "Fixed units: 7", "Conclusion: " + benchmarkdesign.DesignConclusion, "Artifact: /tmp/design-render"} {
		if !strings.Contains(plain.String(), want) {
			t.Fatalf("plain design output %q does not contain %q", plain.String(), want)
		}
	}

	var encoded bytes.Buffer
	if err := renderBenchmarkDesign(&encoded, true, result); err != nil {
		t.Fatal(err)
	}
	var decoded benchmarkdesign.Result
	if err := json.Unmarshal(encoded.Bytes(), &decoded); err != nil {
		t.Fatalf("decode JSON design output: %v; output=%q", err, encoded.String())
	}
	if decoded.Design.DesignID != result.Design.DesignID || decoded.Profile.Calibration.RunID != result.Profile.Calibration.RunID || decoded.Dir != result.Dir {
		t.Fatalf("JSON design output lost identity: %#v", decoded)
	}

	valid := benchmarkdesign.VerifyResult{Dir: result.Dir, Valid: true, Profile: &result.Profile, Design: &result.Design, Issues: []string{}}
	plain.Reset()
	if err := renderBenchmarkDesignVerification(&plain, false, valid); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain.String(), "VALID: benchmark design") || !strings.Contains(plain.String(), "fixed_units=7") {
		t.Fatalf("unexpected valid verification output: %q", plain.String())
	}

	invalid := benchmarkdesign.VerifyResult{Dir: result.Dir, Valid: false, Issues: []string{"digest mismatch", "source missing"}}
	plain.Reset()
	if err := renderBenchmarkDesignVerification(&plain, false, invalid); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"INVALID: benchmark design", "issues=2", "- digest mismatch", "- source missing"} {
		if !strings.Contains(plain.String(), want) {
			t.Fatalf("invalid verification output %q does not contain %q", plain.String(), want)
		}
	}

	bundle := benchmarkdesign.BundleResult{
		DesignID: "design-render", Output: "/tmp/design-render.tar.gz",
		Digest: "sha256:" + strings.Repeat("a", 64), TreeDigest: "sha256:" + strings.Repeat("b", 64),
		Files: 12, Bytes: 345,
	}
	plain.Reset()
	if err := renderBenchmarkDesignBundle(&plain, false, bundle); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CREATED: benchmark design bundle", "design=design-render", "files=12", "bytes=345"} {
		if !strings.Contains(plain.String(), want) {
			t.Fatalf("bundle output %q does not contain %q", plain.String(), want)
		}
	}
}

func TestBenchmarkDesignCommandsUseOfflineRouting(t *testing.T) {
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })

	err = run([]string{"benchmark", "design-show", "missing-design"})
	if err == nil || !strings.Contains(err.Error(), "benchmark design directory not found") {
		t.Fatalf("offline design routing error=%v", err)
	}
}

func benchmarkDesignRenderFixture() benchmarkdesign.Result {
	return benchmarkdesign.Result{
		Dir: "/tmp/design-render",
		Profile: benchmarkdesign.NoiseProfile{
			Calibration: benchmarkdesign.CalibrationRef{RunID: "aa-render"},
		},
		Design: benchmarkdesign.Design{
			DesignID: "design-render", Conclusion: benchmarkdesign.DesignConclusion,
			SampleSize: benchmarkdesign.SampleSizePlan{FixedUnits: 7, FixedBlocks: 14},
		},
	}
}

func removeBenchmarkDesignOption(args []string, option string) []string {
	result := make([]string, 0, len(args)-2)
	for index := 0; index < len(args); index++ {
		if args[index] == option && index+1 < len(args) {
			index++
			continue
		}
		result = append(result, args[index])
	}
	return result
}

func replaceBenchmarkDesignOption(args []string, option, value string) []string {
	result := append([]string(nil), args...)
	for index := 0; index+1 < len(result); index++ {
		if result[index] == option {
			result[index+1] = value
			return result
		}
	}
	return result
}
