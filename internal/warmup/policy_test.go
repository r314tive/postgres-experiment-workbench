package warmup

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func TestDefaultPolicyAndFirstEligibleWindow(t *testing.T) {
	p := DefaultPolicy()
	if p != (Policy{5, 15, 4, 2, 5, 10}) {
		t.Fatal(p)
	}
	// The first probe has already left the window at second five.
	series := []float64{1, 200, 200, 200, 200, 200}
	for end := 0; end < len(series); end++ {
		d, err := Evaluate(p, series[:end])
		if err != nil || d.Status != Warming || d.Windows == nil || len(d.Windows) != max(0, end-4) {
			t.Fatalf("second %d: %+v %v", end, d, err)
		}
	}
	d, err := Evaluate(p, series)
	want := []Window{
		{EndSecond: 5, MeanTPS: 200, Stable: true, Streak: 1},
		{EndSecond: 6, MeanTPS: 200, Stable: true, Streak: 2},
	}
	if err != nil || d.Status != Stable || !slices.Equal(d.Windows, want) {
		t.Fatalf("first stable endpoint: %+v %v", d, err)
	}
	if _, err := Evaluate(p, append(series, 1)); err == nil {
		t.Fatal("accepted a sample after the first stable endpoint")
	}
}

func TestThresholdsAndPopulationCV(t *testing.T) {
	p := Policy{2, 3, 2, 2, 20, 10}
	// At mean 100, both the +20 and -20 slopes are exactly on the
	// boundary. The population SD is 10, not the sample SD of sqrt(200).
	series := []float64{90, 110, 90}
	d, err := Evaluate(p, series)
	if err != nil || d.Status != Stable || len(d.Windows) != 2 {
		t.Fatalf("thresholds: %+v %v", d, err)
	}
	for i, w := range d.Windows {
		if !w.Stable || w.SlopePct != []float64{20, -20}[i] || w.CVPct != 10 || w.MeanTPS != 100 {
			t.Fatal(w)
		}
	}
	for _, field := range []string{"slope", "cv"} {
		q := p
		if field == "slope" {
			q.MaxSlopePct = math.Nextafter(20, 0)
		} else {
			q.MaxCVPct = math.Nextafter(10, 0)
		}
		d, err = Evaluate(q, series)
		if err != nil || d.Status != Inconclusive || d.Windows[0].Stable || d.Windows[1].Stable {
			t.Fatalf("stricter %s threshold: %+v %v", field, d, err)
		}
	}
}

func TestSlopeUsesAllSamples(t *testing.T) {
	// The endpoints agree, but OLS over all four points yields +2 TPS/s.
	p := Policy{4, 5, 4, 2, 2, 100}
	d, err := Evaluate(p, []float64{100, 90, 110, 100})
	if err != nil || d.Status != Warming || len(d.Windows) != 1 {
		t.Fatalf("prefix: %+v %v", d, err)
	}
	w := d.Windows[0]
	if w.MeanTPS != 100 || w.SlopePct != 2 || w.CVPct != math.Sqrt(50) || !w.Stable {
		t.Fatal(w)
	}
}

func TestResetAndStopAtMaximum(t *testing.T) {
	p := Policy{2, 5, 2, 2, 0, 0}
	for _, last := range []float64{7, 9} {
		d, err := Evaluate(p, []float64{3, 3, 7, 7, last})
		if err != nil || len(d.Windows) != 4 {
			t.Fatalf("reset: %+v %v", d, err)
		}
		want, streak := Stable, 2
		if last == 9 {
			want, streak = Inconclusive, 0
		}
		if d.Status != want {
			t.Fatalf("status: %+v", d)
		}
		for i, expected := range []int{1, 0, 1, streak} {
			if w := d.Windows[i]; w.Streak != expected || w.Stable != (expected != 0) || w.EndSecond != i+2 {
				t.Fatal(w)
			}
		}
	}
}

func TestFiniteBounds(t *testing.T) {
	p := Policy{2, 3, 2, 2, 0, 0}
	for _, value := range []float64{math.SmallestNonzeroFloat64, 0.1, 1e9} {
		d, err := Evaluate(p, []float64{value, value, value})
		if err != nil || d.Status != Stable || d.Windows[0].MeanTPS != value {
			t.Fatalf("constant %g: %+v %v", value, d, err)
		}
	}
	d, err := Evaluate(p, []float64{1e9, math.Nextafter(1e9, 0), 1e9})
	if err != nil || d.Status != Inconclusive || d.Windows[0].CVPct <= 0 {
		t.Fatalf("near-constant: %+v %v", d, err)
	}
	p = Policy{2, 60, 2, 59, 100, 100}
	series := make([]float64, 60)
	for i := range series {
		series[i] = []float64{1e9, math.SmallestNonzeroFloat64}[i%2]
	}
	d, err = Evaluate(p, series)
	if err != nil || d.Status != Inconclusive || len(d.Windows) != 59 {
		t.Fatalf("60-second boundary: %+v %v", d, err)
	}
	if _, err := json.Marshal(d); err != nil {
		t.Fatalf("nonfinite decision: %v", err)
	}
	if _, err := Evaluate(p, append(series, 1)); err == nil {
		t.Fatal("accepted 61 seconds")
	}
}

func TestRejectInvalidPolicyAndInput(t *testing.T) {
	for _, p := range []Policy{
		{}, {1, 3, 2, 2, 0, 0}, {4, 3, 2, 2, 0, 0}, {2, 61, 2, 2, 0, 0},
		{2, 4, 1, 2, 0, 0}, {2, 4, 3, 2, 0, 0}, {2, 4, 2, 1, 0, 0},
		{3, 4, 2, 3, 0, 0}, {2, 4, 2, math.MaxInt, 0, 0},
		{2, 4, 2, 2, -1, 0}, {2, 4, 2, 2, 0, -1}, {2, 4, 2, 2, 101, 0}, {2, 4, 2, 2, 0, 101},
		{2, 4, 2, 2, math.NaN(), 0}, {2, 4, 2, 2, 0, math.NaN()},
		{2, 4, 2, 2, math.Inf(1), 0}, {2, 4, 2, 2, 0, math.Inf(-1)},
	} {
		if p.Validate() == nil {
			t.Errorf("validated invalid policy %+v", p)
		}
		if _, err := Evaluate(p, nil); err == nil {
			t.Errorf("accepted invalid policy %+v", p)
		}
	}
	for _, value := range []float64{0, -1, math.Nextafter(1e9, math.Inf(1)), math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := Evaluate(DefaultPolicy(), []float64{value, 1, 1, 1, 1, 1}); err == nil {
			t.Errorf("accepted invalid early probe %g", value)
		}
	}
}
