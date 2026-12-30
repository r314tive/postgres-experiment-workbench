package benchmarkab

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
)

func TestVerifiedSeedSensitivity(t *testing.T) {
	fixture := produceCounterbalancedABFixture(t)
	r := fixture.result
	v, err := Verify(fixture.root, r.ArtifactDir)
	if err != nil || !v.Valid || !v.IsValid() {
		t.Fatal(v.Issues, err)
	}
	before, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "Seed sensitivity (analysis only"
	var out bytes.Buffer
	if err := RenderRunReport(&out, r); err != nil || strings.Count(out.String(), marker) != 1 {
		t.Fatal(out.String(), err)
	}
	for _, line := range []string{"decision=equivalent-within-threshold", "Median sensitivity", "arithmetic means", "insufficient units"} {
		if !strings.Contains(out.String(), line) {
			t.Fatalf("missing %q: %s", line, out.String())
		}
	}
	out.Reset()
	if err := RenderVerify(&out, v); err != nil || strings.Count(out.String(), marker) != 1 {
		t.Fatal(out.String(), err)
	}
	after, err := json.Marshal(v)
	if err != nil || !bytes.Equal(before, after) || bytes.Contains(after, []byte(marker)) || bytes.Contains(summaryBytes(r), []byte(marker)) {
		t.Fatal("seed diagnostic leaked into stored output")
	}
	// Both descriptive displays must survive the same verification.
	v.baselineTail = &trialTail{6000, 3200, len(r.Blocks)}
	v.candidateTail = &trialTail{8000, 3200, len(r.Blocks)}
	out.Reset()
	if err := RenderVerify(&out, v); err != nil || !strings.Contains(out.String(), marker) ||
		!strings.Contains(out.String(), "Performance decision=") || !strings.Contains(out.String(), "baseline=6000 candidate=8000") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := RenderReport(&out, r); err != nil || strings.Contains(out.String(), marker) {
		t.Fatal("unverified assertion", out.String(), err)
	}
	// Even a self-consistent summary and digest must not produce an
	// explanation when the recorded interval differs from a fresh replay.
	r.Analysis.CILowPct = -0.5
	r.Digest, err = resultDigest(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeResultArtifacts(r.ArtifactDir, r); err != nil {
		t.Fatal(err)
	}
	v, err = Verify(fixture.root, r.ArtifactDir)
	if err != nil || v.Result == nil || v.Valid || len(v.Issues) != 1 || v.Issues[0] != "paired analysis does not match independent recomputation" {
		t.Fatalf("expected a rejected assertion: %+v, %v", v, err)
	}
	out.Reset()
	if err := RenderVerify(&out, v); err != nil || !strings.HasPrefix(out.String(), "FAIL:") || strings.Contains(out.String(), marker) {
		t.Fatal(out.String(), err)
	}
}

func TestSeedSensitivitySkipsHistoricalArtifacts(t *testing.T) {
	for _, fixture := range []counterbalancedABFixture{produceVersionedABFixture(t, true), produceABV40Fixture(t)} {
		r := fixture.result
		v, err := Verify(fixture.root, r.ArtifactDir)
		if err != nil || !v.Valid || !v.IsValid() || v.Result == nil {
			t.Fatal(r.SchedulerVersion, v.Issues, err)
		}
		var out bytes.Buffer
		if err := RenderVerify(&out, v); err != nil || !strings.HasPrefix(out.String(), "PASS:") || strings.Contains(out.String(), "Seed sensitivity") {
			t.Fatal(r.SchedulerVersion, out.String(), err)
		}
	}
}

func TestSeedSensitivityDoesNotOverrideTerminalGates(t *testing.T) {
	threshold := 3.
	block := benchmarkcompare.PairedBlock{Valid: true, Baseline: 100, Candidate: 80}
	units := make([]benchmarkcompare.CounterbalanceUnit, 5)
	for i := range units {
		units[i] = benchmarkcompare.CounterbalanceUnit{AB: block, BA: block}
	}
	for _, tc := range []struct {
		status, decision, direction, qualification, note string
		show                                             bool
	}{
		{"failed", "regressed", "higher", benchmarkqualify.BookendStatusRecordedPolicyPassed, "", true},
		{"inconclusive", "inconclusive", "lower", "unqualified", "cannot qualify this host", true},
		{"inconclusive", "inconclusive", "lower", benchmarkqualify.BookendStatusRecordedPolicyPassed, "outside the bootstrap", true},
		{"invalid", "invalid", "lower", "unqualified", "", false},
	} {
		opts := benchmarkcompare.PairedOptions{Direction: tc.direction, RegressionThresholdPct: &threshold, MinUnits: 5, BootstrapResamples: 1000, ConfidenceLevel: 0.95}
		r := Result{SchemaVersion: RunSchemaVersion, SchedulerVersion: SchedulerVersion, Status: tc.status, Decision: tc.decision,
			Analysis: benchmarkcompare.AnalyzePaired(units, opts)}
		r.Qualification.Assessment.Status = tc.qualification
		if tc.status == "inconclusive" {
			if r.Analysis.Decision != "improved" {
				t.Fatal("expected a passing statistical analysis")
			}
		}
		var run, verify bytes.Buffer
		if err := RenderRunReport(&run, r); err != nil {
			t.Fatal(err)
		}
		if err := RenderVerify(&verify, VerifyResult{Result: &r, Valid: true}); err != nil {
			t.Fatal(err)
		}
		for _, out := range []string{run.String(), verify.String()} {
			if strings.Contains(out, "Seed sensitivity") != tc.show ||
				strings.Contains(out, "cannot qualify this host") != (tc.note == "cannot qualify this host") ||
				strings.Contains(out, "outside the bootstrap") != (tc.note == "outside the bootstrap") ||
				tc.status == "inconclusive" && strings.Contains(out, "improved") {
				t.Fatalf("%+v: %s", tc, out)
			}
		}
	}
}
