package warmup

import (
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/hostseries"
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

// The v2 diagnostic adds dataset checks but makes no claim about host
// evidence. Replaying a v2 archive must still produce its original bytes.
func TestRenderDatasetReportBytes(t *testing.T) {
	p := DefaultPolicy()
	r := renderResult(t, p, 31660.767135, 32039.120194, 32495.548146, 37549.928648, 34964.310854, 33561.293074)
	r.ServerVersion = "17.7 (Homebrew)"
	*r.MeasuredTPS = 33807.072549
	o := Observation{Policy: p, Status: Stable, Result: &r, Dataset: unchangedDataset(true)}
	for _, tc := range []struct {
		render func(io.Writer) error
		digest string
	}{
		{o.RenderHTML, "sha256:c9a735405cd1a4f747a50846958272513280b252424812d3d2f21bbb1337c0da"},
		{o.RenderMarkdown, "sha256:7f6d779e8157a277688a655053e732062fc5bdc0ee3befcf2eef3535f1fcbfea"},
	} {
		var b strings.Builder
		if err := tc.render(&b); err != nil {
			t.Fatal(err)
		}
		if got := evidence.DigestBytes([]byte(b.String())); got != tc.digest {
			t.Errorf("v2 report digest changed: %s", got)
		}
	}
}

func unchangedDataset(measured bool) *Dataset {
	d := &Dataset{Status: "unchanged"}
	phases := []string{beforeWarmup, afterWarmup}
	if measured {
		phases = append(phases, afterMeasurement)
	}
	s := snapshotFixture()
	for i, phase := range phases {
		d.Checkpoints = append(d.Checkpoints, Checkpoint{
			Phase: phase, ElapsedNS: int64(i+1) * int64(3*time.Second), Snapshot: s, Digest: s.Digest(), GuardOK: true,
		})
	}
	return d
}

func TestRenderHostSeries(t *testing.T) {
	p := probePolicy()
	r := renderResult(t, p, 100, 100, 100)
	zero := uint64(0)
	load := 3.25
	h := &hostseries.Summary{
		Warmup: hostseries.PhaseSummary{
			Samples: 6, DurationNS: int64(3 * time.Second), Coverage: hostseries.Complete, MaxGapNS: int64(hostseries.Interval),
			Load1:    hostseries.LoadSummary{Status: hostseries.Complete, Max: &load},
			Pageouts: hostseries.CounterSummary{Status: hostseries.Complete, Delta: &zero},
			Swapouts: hostseries.CounterSummary{Status: hostseries.Unavailable},
		},
		Measure: &hostseries.PhaseSummary{
			Samples: 2, DurationNS: int64(2 * time.Second), Coverage: hostseries.Incomplete, MaxGapNS: int64(1500 * time.Millisecond),
			Load1:    hostseries.LoadSummary{Status: hostseries.Incomplete},
			Pageouts: hostseries.CounterSummary{Status: hostseries.Incomplete},
			Swapouts: hostseries.CounterSummary{Status: hostseries.Incomplete},
		},
		Recovery: hostseries.PhaseSummary{
			Samples: 4, DurationNS: int64(2 * time.Second), Coverage: hostseries.Complete, MaxGapNS: int64(hostseries.Interval),
			Load1:    hostseries.LoadSummary{Status: hostseries.Unavailable},
			Pageouts: hostseries.CounterSummary{Status: hostseries.CounterReset},
			Swapouts: hostseries.CounterSummary{Status: hostseries.Unavailable},
		},
	}
	cumulative := uint64(70125)
	o := Observation{Policy: p, Status: Stable, Result: &r, Dataset: unchangedDataset(true), Host: h, HostBookends: &HostBookends{
		Before: hostseries.Sample{Reading: hostseries.Reading{Load1: &load, Pageouts: &cumulative, Swapouts: &zero}},
		After:  hostseries.Sample{Reading: hostseries.Reading{Swapouts: &zero}},
	}}
	renderObservation(t, o, "macOS host observations", "Gap upper bound", "Peak 1-minute load", "Pageouts (pages)", "Swapouts (pages)",
		"Longest read", "1.5s", "Complete", "Incomplete", "Counter reset", "Unavailable", "3.25", "in pages, not bytes",
		"After recovery", "Total pageouts (pages)", "70125", "they are not the phase deltas")
	for _, tc := range []struct {
		render func(io.Writer) error
		row    string
	}{
		{o.RenderHTML, "<td>3.25</td><td>0</td><td>Unavailable</td>"},
		{o.RenderMarkdown, "| 3.25 | 0 | Unavailable |"},
	} {
		var b strings.Builder
		if err := tc.render(&b); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), tc.row) {
			t.Error("observed zero should be distinct from an unavailable counter")
		}
	}
}

func TestRenderHostNoMeasurement(t *testing.T) {
	p := probePolicy()
	r := renderResult(t, p, 100, 200, 100, 200)
	h := &hostseries.Summary{}
	o := Observation{Policy: p, Status: Inconclusive, Result: &r, Dataset: unchangedDataset(false), Host: h, HostBookends: &HostBookends{}}
	renderObservation(t, o, "macOS host observations", "Recovery", "does not establish that the host was idle", "No measurement was run.")
	for _, render := range []func(io.Writer) error{o.RenderHTML, o.RenderMarkdown} {
		var b strings.Builder
		if err := render(&b); err != nil {
			t.Fatal(err)
		}
		s := b.String()
		if strings.Contains(s, "| Measurement |") || strings.Contains(s, "<td>Measurement</td>") {
			t.Fatal("inconclusive diagnostic has no host measurement phase")
		}
	}
	h.Measure = &hostseries.PhaseSummary{}
	if err := o.RenderHTML(io.Discard); err == nil {
		t.Fatal("accepted host measurement phase on inconclusive diagnostic")
	}
	h.Measure = nil
	o.HostBookends = nil
	if err := o.RenderHTML(io.Discard); err == nil {
		t.Fatal("accepted host summary without bookends")
	}
	o.HostBookends = &HostBookends{}
	o.Dataset = nil
	if err := o.RenderMarkdown(io.Discard); err == nil {
		t.Fatal("accepted host summary without dataset checks")
	}
}
