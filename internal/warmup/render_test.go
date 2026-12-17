package warmup

import (
	"errors"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func renderResult(t *testing.T, p Policy, probes ...float64) Result {
	t.Helper()
	decision, err := Evaluate(p, probes)
	if err != nil {
		t.Fatal(err)
	}
	r := Result{Decision: decision, TPS: probes, ServerVersion: "17.7"}
	if decision.Status == Stable {
		measured := 4321.125
		r.MeasuredTPS = &measured
	}
	return r
}

func renderBoth(t *testing.T, p Policy, r Result, want ...string) (string, string) {
	t.Helper()
	var html, md strings.Builder
	if err := RenderHTML(&html, p, r); err != nil {
		t.Fatal(err)
	}
	if err := RenderMarkdown(&md, p, r); err != nil {
		t.Fatal(err)
	}
	for _, s := range want {
		if !strings.Contains(html.String(), s) || !strings.Contains(md.String(), s) {
			t.Errorf("missing %q in HTML or Markdown", s)
		}
	}
	return html.String(), md.String()
}

func TestRenderStable(t *testing.T) {
	p := DefaultPolicy()
	r := renderResult(t, p, 50, 100, 100, 100, 100, 100)
	html, md := renderBoth(t, p, r, "stable", "2 consecutive windows met both limits", "probe 6 of 15", "4321 TPS in a separate 2-second run", "17.7", "Local diagnostic only", "TPS excludes initial connection time", "absolute slope ≤ 5%/s and CV ≤ 10%", "population standard deviation")
	if !strings.Contains(md, "| 4 | 100 | — | — | — | — | — | Before first check |") || !strings.Contains(md, "| 5 | 100 | 2–5 | 100 | 0%/s | 0% | 1 | Within limits |") {
		t.Fatalf("first scored window off by one:\n%s", md)
	}
	if strings.Count(html, "<i class=") != 6 || strings.Count(html, "4321") != 1 || !strings.Contains(html, `style="height:50%"`) {
		t.Fatal("chart should show six one-second probes only, scaled to peak probe TPS")
	}
}

func TestRenderInconclusiveAfterOneGoodWindow(t *testing.T) {
	p := Policy{MinSeconds: 2, MaxSeconds: 4, Window: 2, Consecutive: 2, MaxSlopePct: 5, MaxCVPct: 10}
	r := renderResult(t, p, 90, 100, 60, 60)
	html, md := renderBoth(t, p, r, "inconclusive", "Used all 4 probes", "Longest streak: 1 of 2", "No measurement was run.", "Absolute slope above 5%/s; CV above 10%", "-50%/s", "25%")
	if !strings.Contains(md, "| 4 | 60 | 3–4 | 60 | 0%/s | 0% | 1 | Within limits |") || strings.Contains(html+md, "2-second run") {
		t.Fatal("a partial streak must not imply a measurement")
	}
}

func TestRenderThresholds(t *testing.T) {
	p := Policy{MinSeconds: 3, MaxSeconds: 4, Window: 3, Consecutive: 2, MaxSlopePct: 5, MaxCVPct: 10}
	r := renderResult(t, p, 100, 200, 100, 200)
	_, md := renderBoth(t, p, r, "CV above 10%")
	if strings.Contains(md, "Absolute slope above") {
		t.Fatal("flat but variable windows failed for the wrong reason")
	}
	if PercentLabel(math.Nextafter(-5, -6), 5) == "-5%" {
		t.Fatal("rounding hid an absolute slope above the limit")
	}
}

type rejectReport struct{}

func (rejectReport) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestRenderOffline(t *testing.T) {
	p := DefaultPolicy()
	r := renderResult(t, p, 100, 100, 100, 100, 100, 100)
	r.ServerVersion = "17`\n<script>alert(1)</script>"
	html, md := renderBoth(t, p, r)
	for _, s := range []string{"<script", "src=", "href=", "url(", "ZgotmplZ"} {
		if strings.Contains(html, s) {
			t.Errorf("unexpected %q in standalone report", s)
		}
	}
	if !strings.Contains(html, "default-src 'none'") || !strings.Contains(html, "&lt;script&gt;") || !strings.Contains(md, "17\\x60\\n<script>") {
		t.Fatal("server label was not safely quoted")
	}
	for _, render := range []func(io.Writer, Policy, Result) error{RenderHTML, RenderMarkdown} {
		if err := render(rejectReport{}, p, r); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("writer error lost: %v", err)
		}
		missing := r
		missing.MeasuredTPS = nil
		if err := render(io.Discard, p, missing); err == nil {
			t.Error("rendered stable result without measurement")
		}
	}
}

func renderObservation(t *testing.T, o Observation, want ...string) {
	t.Helper()
	for _, render := range []func(io.Writer) error{o.RenderHTML, o.RenderMarkdown} {
		var b strings.Builder
		if err := render(&b); err != nil {
			t.Fatal(err)
		}
		report := b.String()
		for _, s := range want {
			if !strings.Contains(report, s) {
				t.Errorf("missing %q in observation report", s)
			}
		}
		if o.Status == Failed {
			for _, s := range []string{"One-second probes", "TPS in a separate", "No measurement was run", "PostgreSQL 17"} {
				if strings.Contains(report, s) {
					t.Errorf("failure report should not include %q", s)
				}
			}
		}
		if err := render(rejectReport{}); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("writer error lost: %v", err)
		}
	}
}

func TestRenderDataset(t *testing.T) {
	p := probePolicy()
	r := renderResult(t, p, 100, 100, 100)
	s := snapshotFixture()
	d := &Dataset{Status: "unchanged"}
	for i, phase := range []string{beforeWarmup, afterWarmup, afterMeasurement} {
		d.Checkpoints = append(d.Checkpoints, Checkpoint{
			Phase: phase, ElapsedNS: int64(i) * 5e9, Snapshot: s, Digest: s.Digest(), GuardOK: true,
		})
	}
	o := Observation{Policy: p, Status: Stable, Result: &r, Dataset: d}
	renderObservation(t, o, "Dataset · unchanged", "Before warmup", "After warmup", "After measurement",
		"100000", "Branches", "Tellers", "History", "Writes", "DDL", s.Digest(), "warm caches", "4321 TPS")

	r = renderResult(t, p, 100, 200, 100, 200)
	o.Status = Inconclusive
	d.Checkpoints = d.Checkpoints[:2]
	renderObservation(t, o, "Dataset · unchanged", "After warmup", "No measurement was run.")

	// Committed mutations followed by restoration can leave both digests equal.
	d.Checkpoints[1].Writes = 2
	for _, render := range []func(io.Writer) error{o.RenderHTML, o.RenderMarkdown} {
		if err := render(io.Discard); err == nil {
			t.Fatal("accepted contradictory journal")
		}
	}
	d.Status, d.Changes = "changed", []string{"2 committed write statements"}
	o.Status, o.Result = Failed, nil
	renderObservation(t, o, "Dataset · changed", s.Digest(), "2 committed write statements", "No verified TPS.")
	o.Dataset = &Dataset{Status: "incomplete", Checkpoints: []Checkpoint{}}
	renderObservation(t, o, "Dataset · incomplete", "No checkpoint was recorded.", "No verified TPS.")
}

func TestRenderRejectsMixedOutcomes(t *testing.T) {
	p := DefaultPolicy()
	r := renderResult(t, p, 100, 100, 100, 100, 100, 100)
	changed := &Dataset{Status: "changed"}
	for _, o := range []Observation{
		{Policy: p, Status: Stable, Result: &r, Dataset: changed},
		{Policy: p, Status: Stable, Result: &r, Dataset: &Dataset{Status: "unchanged"}},
		{Policy: p, Status: Inconclusive, Result: &r},
		{Policy: p, Status: Failed, Result: &r, Dataset: changed},
		{Policy: p, Status: Failed, Dataset: &Dataset{Status: "unchanged"}},
		{Policy: p, Status: Stable, Dataset: changed},
	} {
		for _, render := range []func(io.Writer) error{o.RenderHTML, o.RenderMarkdown} {
			var b strings.Builder
			if err := render(&b); err == nil || b.Len() != 0 {
				t.Errorf("rendered inconsistent observation %+v", o)
			}
		}
	}
}

// Original v1 reports from a three-probe run. Adding v2 evidence should not
// change the bytes produced by offline replay of this archived observation.
func TestRenderLegacyReportBytes(t *testing.T) {
	p := Policy{MinSeconds: 2, MaxSeconds: 3, Window: 2, Consecutive: 2}
	r := renderResult(t, p, 35385.213393, 38932.00658, 36561.166931)
	r.ServerVersion = "17.7 (Homebrew)"
	html, md := renderBoth(t, p, r)
	if evidence.DigestBytes([]byte(html)) != "sha256:09111002e219bf9ea7093b02a88a1b861b85811b5bcbaddefe3707680f90a4e3" {
		t.Error("legacy HTML changed")
	}
	if evidence.DigestBytes([]byte(md)) != "sha256:ef165824e01e9b9face560da9447a74b0607be88b1ae5e3cb05d825c97665c32" {
		t.Error("legacy Markdown changed")
	}
}
