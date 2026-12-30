package benchmarkcompare

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
)

// Two overlapping windows of measured pgbench trial means in microseconds,
// PostgreSQL 17.7, synthetic delays, one client. Each row is A,B in AB,
// then A,B in BA. This exercises the estimator, not host qualification.
func TestSeedSensitivityMixedLatency(t *testing.T) {
	rows := [][4]float64{
		{25424, 24938, 25759, 25184}, {25488, 25044, 25577, 24921},
		{25499, 25166, 25411, 24993}, {25409, 30095, 25468, 29930},
		{25536, 24942, 25418, 24908}, {25400, 25034, 25565, 25085},
		{27470, 25095, 25536, 25081}, {25377, 24856, 25582, 25050},
		{25794, 30648, 25460, 29902}, {25399, 31095, 25873, 29936},
		{25368, 25168, 25440, 25055}, {25491, 25052, 26270, 24997},
		{25522, 24982, 25556, 24923}, {25401, 25062, 25646, 24943},
		{28476, 29897, 25513, 29879}, {25943, 25761, 25435, 24936},
	}
	var units []CounterbalanceUnit
	for _, r := range rows {
		units = append(units, CounterbalanceUnit{
			AB: PairedBlock{Valid: true, Baseline: r[0], Candidate: r[1]},
			BA: PairedBlock{Valid: true, Baseline: r[2], Candidate: r[3]},
		})
	}
	threshold := 3.0
	for _, tc := range []struct {
		start int
		seed  uint64
		want  string
		ids   []int
	}{
		{0, 1, "inconclusive", []int{4, 9, 10, 15}},
		{0, 2, "improved", []int{4, 9, 10, 15}},
		{1, 1, "improved", []int{3, 8, 9, 14}},
		{1, 2, "inconclusive", []int{3, 8, 9, 14}},
	} {
		a := AnalyzePaired(units[tc.start:tc.start+15], PairedOptions{
			Direction: "lower", RegressionThresholdPct: &threshold, MinUnits: 5,
			BootstrapResamples: 10000, ConfidenceLevel: 0.95, Seed: tc.seed,
		})
		if a.Decision != tc.want {
			t.Fatalf("start %d seed %d: %s, want %s", tc.start, tc.seed, a.Decision, tc.want)
		}
		before, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		r, ok := a.seedRisk()
		// 4 adverse units. A bootstrap median is adverse with probability
		// P(Bin(15,4/15)>=8). The gap makes even the interpolated endpoint
		// positive at exactly 250 adverse draws; 251 makes it adverse.
		want := 0.4033050326863738 // P(Bin(10000,0.025450375424111576)<=250)
		if tc.want == "improved" {
			want = 1 - want
		}
		if !ok || !slices.Equal(r.adverse, tc.ids) {
			t.Fatalf("start %d seed %d: %+v", tc.start, tc.seed, r)
		}
		for _, p := range []riskRange{r.status, r.decision} {
			if math.Abs(p.low-want) > 1e-12 || math.Abs(p.high-want) > 1e-12 {
				t.Fatalf("start %d seed %d: %+v should bracket %g", tc.start, tc.seed, p, want)
			}
		}
		if s := a.SeedSensitivity(); !strings.Contains(s, "4/15") || !strings.Contains(s, "10000") {
			t.Fatal(s)
		}
		after, err := json.Marshal(a)
		if err != nil || string(before) != string(after) {
			t.Fatal("seed diagnostic mutated the recorded analysis")
		}
	}
}

func TestSeedSensitivityNameOnly(t *testing.T) {
	// Five measured units. None is worse than the margin; exactly one
	// fails to improve. Only the name of the passing result can change.
	rows := [][4]float64{
		{15933, 16524, 18632, 16749}, {14956, 13894, 15092, 15253},
		{16200, 15210, 17098, 14949}, {17864, 15304, 18660, 15759},
		{17638, 17941, 19449, 19700},
	}
	var units []CounterbalanceUnit
	for _, v := range rows {
		units = append(units, CounterbalanceUnit{
			AB: PairedBlock{Valid: true, Baseline: v[0], Candidate: v[1]},
			BA: PairedBlock{Valid: true, Baseline: v[2], Candidate: v[3]},
		})
	}
	threshold := 3.0
	for _, seed := range []uint64{0, 3} {
		a := AnalyzePaired(units, PairedOptions{
			Direction: "lower", RegressionThresholdPct: &threshold, MinUnits: 5,
			BootstrapResamples: 1000, ConfidenceLevel: 0.90, Seed: seed,
		})
		want, name := 0.157380005559, "no-regression"
		if seed == 3 {
			want, name = 1-want, "improved"
		}
		r, ok := a.seedRisk()
		if !ok || a.Decision != name || a.Status != "passed" || r.status.high != 0 ||
			math.Abs(r.decision.low-want) > 1e-10 || math.Abs(r.decision.high-want) > 1e-10 {
			t.Fatalf("seed %d %s: %+v, want %s and probability near %g", seed, a.Decision, r, name, want)
		}
	}
}

// Enumerate ordered samples independently of the rank-count formula.
// Include repeats, a midpoint on the boundary and both directions.
func TestSeedMedianMass(t *testing.T) {
	for _, raw := range [][]float64{{-2, -1, 0, 0, 4}, {-5, -2, 0, 0, 2, 7}, {-1, 0, 1e-30, 1, 1, 1}} {
		n := len(raw)
		for _, sign := range []float64{1, -1} {
			values := slices.Clone(raw)
			if sign < 0 {
				slices.Reverse(values)
			}
			for _, cut := range []float64{-2, 0, 0.5} {
				for _, inclusive := range []bool{false, true} {
					hit := func(x float64) bool { return sign*x < cut || inclusive && sign*x == cut }
					var count, total int
					sample := make([]float64, n)
					var visit func(int)
					visit = func(k int) {
						if k < n {
							for _, z := range raw {
								sample[k] = z
								visit(k + 1)
							}
							return
						}
						median, err := separate.percentile(sample, 0.5)
						if err != nil {
							t.Fatal(err)
						}
						if hit(median) {
							count++
						}
						total++
					}
					visit(0)
					got := medianMass(values, hit)
					if want := float64(count) / float64(total); got != want {
						t.Fatalf("values %v cut %g inclusive=%t: got %.17g, want %d/%d", values, cut, inclusive, got, count, total)
					}
				}
			}
		}
	}
}

// A non-integer type-7 position leaves just one undecided count. When
// the position is integral, both bounds must equal the same binomial tail.
func TestSeedEndpointRanks(t *testing.T) {
	for _, tc := range []struct {
		b       int
		q       float64
		reverse bool
		want    riskRange
	}{
		{4, 0.25, false, riskRange{11.0 / 16, 15.0 / 16}},
		{4, 0.25, true, riskRange{1.0 / 16, 5.0 / 16}},
		{5, 0.25, false, riskRange{26.0 / 32, 26.0 / 32}},
		{5, 0.25, true, riskRange{6.0 / 32, 6.0 / 32}},
		{1000000, 0.975, true, riskRange{0.002092903892368211, 0.002092903892368211}},
	} {
		p := 0.5
		if tc.b == 1000000 {
			p = 0.025450375424111576
		}
		got := endpointRisk(tc.b, p, tc.q, tc.reverse)
		if tc.b == 1000000 {
			got = got.complement()
			// P(X<=25000) is the upper bound after complementing.
			if got.high-got.low > 0.00015 || got.low < 0 {
				t.Fatal(got)
			}
		} else if math.Abs(got.low-tc.want.low) > 1e-12 {
			t.Fatal(tc, got)
		}
		if math.Abs(got.high-tc.want.high) > 1e-11 {
			t.Fatal(tc, got)
		}
	}
}

func TestSeedInterpolationAmbiguity(t *testing.T) {
	initial := riskRange{.25, .75}
	hit := func(x float64) bool { return x < 0 }
	for _, tc := range []struct {
		values []float64
		want   riskRange
	}{
		{[]float64{-2, -1, 1, 2, 3}, initial},
		{[]float64{-1, 1, 2, 3, 4}, riskRange{.25, .25}},
		{[]float64{-5, -4, -3, 1, 2}, riskRange{.75, .75}},
		{[]float64{-5, -4, -3, 1}, initial},
	} {
		if got := resolveCrossing(initial, tc.values, hit, 4, .5); got != tc.want {
			t.Errorf("%v: got %v, want %v", tc.values, got, tc.want)
		}
	}
}

func TestSeedInterpolationUsesRecordedRounding(t *testing.T) {
	// At B=10000 and 95% confidence the raw upper endpoint falls
	// between ranks 9749 and 9750 (zero based). Make it exactly zero.
	const b = 10000
	q := 0.975
	f := float64(q*(b-1)) - 9749
	lo, hi := -f, 1-f
	if separate.madd(f, hi-lo, lo) != 0 || math.FMA(q, b-1, -9749) <= f {
		t.Fatal("fixture no longer separates rounded and fused interpolation")
	}
	r := riskRange{.25, .75}
	got := resolveCrossing(r, []float64{lo, lo, hi, hi, hi}, func(z float64) bool { return z <= 0 }, b, q)
	if got.low != r.high || got.high != r.high {
		t.Fatal(got)
	}
}

func TestSeedSensitivityUsesWholeUnitsAndClosedMargin(t *testing.T) {
	threshold := 3.0
	for _, tc := range []struct {
		direction       string
		base, candidate float64
		want            string
	}{
		{"lower", 100, 103, "equivalent-within-threshold"},
		{"higher", 100, 97, "equivalent-within-threshold"},
		{"higher", 100, 96, "regressed"},
		{"lower", 100, 96, "improved"},
	} {
		opt := PairedOptions{Direction: tc.direction, RegressionThresholdPct: &threshold, MinUnits: 5, BootstrapResamples: 1000, ConfidenceLevel: 0.95}
		u := pairedUnit(tc.base, tc.candidate, tc.base, tc.candidate)
		partial := pairedUnit(1, 10, 1, 1)
		partial.BA.Valid = false
		units := []CounterbalanceUnit{u, partial, u, u, u, u}
		a := AnalyzePaired(units, opt)
		got, ok := a.seedRisk()
		if !ok || a.Decision != tc.want || got.status.high != 0 || got.decision.high != 0 || slices.Contains(got.adverse, 2) {
			t.Fatalf("%+v => %s, %+v", tc, a.Decision, got)
		}
		if tc.want == "regressed" && !slices.Equal(got.adverse, []int{1, 3, 4, 5, 6}) || tc.want != "regressed" && len(got.adverse) > 0 {
			t.Fatalf("wrong adverse unit IDs: %+v", got)
		}
	}
}

func TestSeedSensitivityUnsupportedInputs(t *testing.T) {
	threshold := 0.0
	opt := PairedOptions{Direction: "higher", RegressionThresholdPct: &threshold, MinUnits: 5, BootstrapResamples: 1000, ConfidenceLevel: 0.95}
	u := pairedUnit(1, 1, 1, 1)
	units := []CounterbalanceUnit{u, u, u, u, u}
	valid := AnalyzePaired(units, opt)
	if s := valid.SeedSensitivity(); !strings.Contains(s, "0/5") {
		t.Fatal(s)
	}
	if s := ReplayPairedV3(units, opt, "arm64").SeedSensitivity(); s != "" {
		t.Fatal(s)
	}
	if s := AnalyzePaired(units[1:], opt).SeedSensitivity(); s != "" {
		t.Fatal(s)
	}
	for _, change := range []func(*PairedAnalysis){
		func(a *PairedAnalysis) { a.Status = "invalid" },
		func(a *PairedAnalysis) { a.Direction = "unknown" },
		func(a *PairedAnalysis) { a.RegressionThresholdPct = nil },
		func(a *PairedAnalysis) { a.ConfidenceLevel = math.NaN() },
		func(a *PairedAnalysis) { a.BootstrapResamples = 1000001 },
		func(a *PairedAnalysis) { a.UnitEffects[0].LogRatio = nil },
		func(a *PairedAnalysis) { a.UnitEffects[1].LogRatio = pairedFloat64(math.Inf(1)) },
		func(a *PairedAnalysis) { a.UnitEffects[2].UnitIndex = 4 },
		func(a *PairedAnalysis) { a.UnitEffects[3].Eligible = false },
		func(a *PairedAnalysis) { a.UnitEffects = a.UnitEffects[:4] },
	} {
		a := valid
		a.UnitEffects = slices.Clone(valid.UnitEffects)
		change(&a)
		if got := a.SeedSensitivity(); got != "" {
			t.Fatal(got)
		}
	}
	valid.UnitsN = maxSeedUnits + 1
	if got := valid.SeedSensitivity(); !strings.HasPrefix(got, "unavailable") {
		t.Fatal(got)
	}
}
