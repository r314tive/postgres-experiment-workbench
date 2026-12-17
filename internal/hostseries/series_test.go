package hostseries

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func testLoad(v float64) *float64 { return &v }
func testCount(v uint64) *uint64  { return &v }

func phaseAt(seconds int) Phase {
	start := int64(time.Duration(seconds) * time.Second)
	p := Phase{
		StartedNS: start, FinishedNS: start + int64(2*time.Second),
		Samples: []Sample{},
	}
	for i := 0; i < 4; i++ {
		ns := start + int64(time.Duration(i)*Interval)
		p.Samples = append(p.Samples, Sample{
			StartedNS: ns, FinishedNS: ns + int64(10*time.Millisecond),
			Reading: Reading{Load1: testLoad(float64(i)), Pageouts: testCount(uint64(i) + 100), Swapouts: testCount(17)},
		})
	}
	return p
}

func validSeries() Series {
	measure, recovery := phaseAt(3), phaseAt(5)
	return Series{Warmup: phaseAt(0), Measure: &measure, Recovery: &recovery}
}

func TestCheckSeparatesPhaseSummaries(t *testing.T) {
	raw := validSeries()
	raw.Recovery.Samples[1].Reading.Load1 = testLoad(8)
	want := raw.Recovery.Samples[1].Reading.Load1
	out, err := Check(raw, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []PhaseSummary{out.Warmup, *out.Measure, out.Recovery} {
		if p.Coverage != Complete || p.Samples != 4 || p.DurationNS != int64(2*time.Second) ||
			p.MaxGapNS != int64(510*time.Millisecond) || p.MaxSampleNS != int64(10*time.Millisecond) ||
			p.Load1.Status != Complete || p.Load1.Max == nil ||
			p.Pageouts.Status != Complete || p.Pageouts.Delta == nil || *p.Pageouts.Delta != 3 ||
			p.Swapouts.Status != Complete || p.Swapouts.Delta == nil || *p.Swapouts.Delta != 0 {
			t.Errorf("unexpected summary %+v", p)
		}
	}
	if *out.Warmup.Load1.Max != 3 || *out.Measure.Load1.Max != 3 || *out.Recovery.Load1.Max != *want {
		t.Fatalf("wrong phase maxima: %+v", out)
	}
	raw.Measure = nil
	if out, err := Check(raw, false); err != nil || out.Measure != nil {
		t.Fatalf("warmup and recovery only: %+v, %v", out, err)
	}
}

func TestCheckMalformedPhase(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Series)
	}{
		{"negative origin", func(s *Series) { s.Warmup.StartedNS = -1 }},
		{"empty interval", func(s *Series) { s.Warmup.FinishedNS = 0 }},
		{"huge phase", func(s *Series) { s.Recovery.FinishedNS = math.MaxInt64 }},
		{"warmup ends late", func(s *Series) { s.Warmup.FinishedNS = s.Measure.StartedNS + 1 }},
		{"measurement missing", func(s *Series) { s.Measure = nil }},
		{"measurement outside", func(s *Series) { s.Measure.FinishedNS = s.Recovery.StartedNS + 1 }},
		{"recovery missing", func(s *Series) { s.Recovery = nil }},
		{"recovery short", func(s *Series) { s.Recovery.FinishedNS-- }},
		{"recovery long", func(s *Series) { s.Recovery.FinishedNS = s.Recovery.StartedNS + int64(RecoveryMax) + 1 }},
		{"excessive sampling", func(s *Series) {
			// Individually ordered/owned and enough for coverage but too
			// many for a half-second cadence over two seconds.
			for i := 1; i < 4; i++ {
				ns := int64(time.Duration(10*i) * time.Millisecond)
				s.Warmup.Samples = append(s.Warmup.Samples[:i], append([]Sample{{StartedNS: ns, FinishedNS: ns + 1}}, s.Warmup.Samples[i:]...)...)
			}
		}},
		{"missing samples", func(s *Series) { s.Warmup.Samples = nil }},
		{"early observation", func(s *Series) { s.Warmup.Samples[0].StartedNS-- }},
		{"overlap observation", func(s *Series) { s.Warmup.Samples[1].StartedNS = s.Warmup.Samples[0].FinishedNS - 1 }},
		{"observe beyond phase", func(s *Series) { s.Warmup.Samples[3].FinishedNS = s.Warmup.FinishedNS + 1 }},
		{"zero-length read", func(s *Series) { s.Warmup.Samples[0].FinishedNS = 0 }},
		{"backdated sample", func(s *Series) { s.Warmup.Samples[1], s.Warmup.Samples[2] = s.Warmup.Samples[2], s.Warmup.Samples[1] }},
		{"invalid reading", func(s *Series) { s.Warmup.Samples[0].Reading.Load1 = testLoad(math.NaN()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := validSeries()
			tc.edit(&raw)
			if _, err := Check(raw, true); err == nil {
				t.Fatal("accepted inconsistent host evidence")
			}
		})
	}
	if _, err := Check(validSeries(), false); err == nil {
		t.Fatal("accepted measurement on inconclusive warmup")
	}
}

func TestCheckFlagsCadenceGaps(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Phase)
	}{
		{"no samples", func(p *Phase) { p.Samples = []Sample{} }},
		{"one observation", func(p *Phase) { p.Samples = p.Samples[:1]; p.FinishedNS = int64(time.Second) }},
		{"late first read", func(p *Phase) { p.Samples = p.Samples[3:] }},
		{"early last read", func(p *Phase) { p.Samples = p.Samples[:2] }},
		{"interior gap", func(p *Phase) { p.Samples = []Sample{p.Samples[0], p.Samples[3]} }},
		{"slow read", func(p *Phase) {
			p.Samples[2].StartedNS = p.Samples[1].FinishedNS
			p.Samples[2].FinishedNS = p.Samples[2].StartedNS + int64(Interval) + 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := validSeries()
			tc.edit(&s.Warmup)
			out, err := Check(s, true)
			got := out.Warmup
			if err != nil || got.Coverage != Incomplete || got.Load1.Status != Incomplete || got.Load1.Max != nil ||
				got.Pageouts.Status != Incomplete || got.Pageouts.Delta != nil || out.Measure.Coverage != Complete {
				t.Fatalf("gap presented as complete coverage: %+v (%v)", out, err)
			}
		})
	}
}

func TestCheckSeparatesUnavailablePartialResetAndZero(t *testing.T) {
	s := validSeries()
	for i := range s.Warmup.Samples {
		s.Warmup.Samples[i].Reading.Load1 = nil
	}
	s.Warmup.Samples[1].Reading.Pageouts = nil
	s.Warmup.Samples[2].Reading.Swapouts = testCount(1)
	out, err := Check(s, true)
	if err != nil {
		t.Fatal(err)
	}
	got := out.Warmup
	if got.Coverage != Complete || got.Load1.Status != Unavailable || got.Load1.Max != nil ||
		got.Pageouts.Status != Incomplete || got.Pageouts.Delta != nil ||
		got.Swapouts.Status != CounterReset || got.Swapouts.Delta != nil {
		t.Fatalf("unexpected handling of missing and reset values: %+v", got)
	}
	// Complete observed zero is a value, even in JSON. Unavailable readings
	// leave the value absent; consumers must not silently fill it in.
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{
		`"load1":{"status":"unavailable"}`,
		`"pageouts":{"status":"incomplete"}`,
		`"swapouts":{"status":"counter_reset"}`,
		`"swapouts":{"status":"complete","delta":0}`,
	} {
		if !strings.Contains(string(data), part) {
			t.Errorf("JSON summary lacks %s: %s", part, data)
		}
	}
}
