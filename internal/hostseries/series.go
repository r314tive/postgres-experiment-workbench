// Package hostseries validates and summarizes phase-owned host observations.
package hostseries

import (
	"fmt"
	"time"
)

const (
	Interval         = 500 * time.Millisecond
	MaxGap           = 1250 * time.Millisecond
	RecoveryDuration = 2 * time.Second
	RecoveryMax      = 3 * time.Second

	maxSpan = 3 * time.Minute
)

const (
	Complete     = "complete"
	Incomplete   = "incomplete"
	Unavailable  = "unavailable"
	CounterReset = "counter_reset"
)

// All timestamps are integer nanoseconds from a common monotonic run origin.
// Each read has a start and end because the kernel values might have been
// observed at different instants within the read.
type Sample struct {
	StartedNS  int64   `json:"started_ns"`
	FinishedNS int64   `json:"finished_ns"`
	Reading    Reading `json:"reading"`
}

type Phase struct {
	StartedNS  int64    `json:"started_ns"`
	FinishedNS int64    `json:"finished_ns"`
	Samples    []Sample `json:"samples"`
}

type Series struct {
	Warmup   Phase  `json:"warmup"`
	Measure  *Phase `json:"measure,omitempty"`
	Recovery *Phase `json:"recovery"`
}

type LoadSummary struct {
	Status string   `json:"status"`
	Max    *float64 `json:"max,omitempty"`
}

type CounterSummary struct {
	Status string  `json:"status"`
	Delta  *uint64 `json:"delta,omitempty"`
}

type PhaseSummary struct {
	Samples     int            `json:"samples"`
	DurationNS  int64          `json:"duration_ns"`
	Coverage    string         `json:"coverage"`
	MaxGapNS    int64          `json:"max_gap_ns"`
	MaxSampleNS int64          `json:"max_sample_ns"`
	Load1       LoadSummary    `json:"load1"`
	Pageouts    CounterSummary `json:"pageouts"`
	Swapouts    CounterSummary `json:"swapouts"`
}

// Summary describes observations, not the cause of host activity. The
// recovery period is kept separate even if its readings look stable.
type Summary struct {
	Warmup   PhaseSummary  `json:"warmup"`
	Measure  *PhaseSummary `json:"measure,omitempty"`
	Recovery PhaseSummary  `json:"recovery"`
}

func Check(series Series, hasMeasurement bool) (Summary, error) {
	if (series.Measure != nil) != hasMeasurement {
		return Summary{}, fmt.Errorf("host measure phase disagrees with warmup outcome")
	}
	if series.Recovery == nil {
		return Summary{}, fmt.Errorf("missing host recovery phase")
	}
	warmup, err := checkPhase(series.Warmup)
	if err != nil {
		return Summary{}, fmt.Errorf("host warmup: %w", err)
	}
	summary := Summary{Warmup: warmup}
	end := series.Warmup.FinishedNS
	if p := series.Measure; p != nil {
		if p.StartedNS < end {
			return Summary{}, fmt.Errorf("host measure starts before warmup ends")
		}
		measurement, err := checkPhase(*p)
		if err != nil {
			return Summary{}, fmt.Errorf("host measure: %w", err)
		}
		summary.Measure = &measurement
		end = p.FinishedNS
	}
	if series.Recovery.StartedNS < end {
		return Summary{}, fmt.Errorf("host recovery starts before final workload phase ends")
	}
	summary.Recovery, err = checkPhase(*series.Recovery)
	if err != nil {
		return Summary{}, fmt.Errorf("host recovery: %w", err)
	}
	recovery := time.Duration(summary.Recovery.DurationNS)
	if recovery < RecoveryDuration || recovery > RecoveryMax {
		return Summary{}, fmt.Errorf("host recovery duration must be between %s and %s", RecoveryDuration, RecoveryMax)
	}
	return summary, nil
}

func checkPhase(p Phase) (PhaseSummary, error) {
	if p.StartedNS < 0 || p.FinishedNS <= p.StartedNS || p.FinishedNS > int64(maxSpan) {
		return PhaseSummary{}, fmt.Errorf("invalid phase interval")
	}
	// Allow an initial reading plus one scheduling slot of slack for the
	// ticker. The count must still fit a cadence over this phase's span.
	duration := p.FinishedNS - p.StartedNS
	if p.Samples == nil || len(p.Samples) > int(duration/int64(Interval))+2 {
		return PhaseSummary{}, fmt.Errorf("missing or oversized sample array")
	}
	out := PhaseSummary{
		Samples: len(p.Samples), DurationNS: duration,
		Coverage: Complete,
	}
	end, prevStart := p.StartedNS, p.StartedNS
	var loadSamples int
	var maximum float64
	var pages, swaps counters
	for i, sample := range p.Samples {
		if sample.StartedNS < end || sample.FinishedNS <= sample.StartedNS || sample.FinishedNS > p.FinishedNS {
			return PhaseSummary{}, fmt.Errorf("sample %d overlaps another read or falls outside phase", i+1)
		}
		if err := sample.Reading.Validate(); err != nil {
			return PhaseSummary{}, fmt.Errorf("sample %d: %w", i+1, err)
		}
		// Conservatively bound the unknown gap between observations. Include
		// edges of the phase and the entirety of each read on either side.
		out.MaxGapNS = max(out.MaxGapNS, sample.FinishedNS-prevStart)
		out.MaxSampleNS = max(out.MaxSampleNS, sample.FinishedNS-sample.StartedNS)
		prevStart, end = sample.StartedNS, sample.FinishedNS
		if v := sample.Reading.Load1; v != nil {
			loadSamples++
			maximum = max(maximum, *v)
		}
		pages.observe(sample.Reading.Pageouts)
		swaps.observe(sample.Reading.Swapouts)
	}
	out.MaxGapNS = max(out.MaxGapNS, p.FinishedNS-prevStart)
	if out.Samples < 2 || out.MaxGapNS > int64(MaxGap) || out.MaxSampleNS > int64(Interval) {
		out.Coverage = Incomplete
	}
	out.Load1.Status = availability(out.Coverage, out.Samples, loadSamples)
	if out.Load1.Status == Complete {
		out.Load1.Max = &maximum
	}
	out.Pageouts = pages.summarize(out.Coverage, out.Samples)
	out.Swapouts = swaps.summarize(out.Coverage, out.Samples)
	return out, nil
}

func availability(coverage string, samples, observed int) string {
	if coverage != Complete {
		return Incomplete
	}
	if observed == 0 {
		return Unavailable
	}
	if observed != samples {
		return Incomplete
	}
	return Complete
}

type counters struct {
	first, last uint64
	count       int
	reset       bool
}

func (c *counters) observe(value *uint64) {
	if value == nil {
		return
	}
	if c.count == 0 {
		c.first = *value
	} else if c.last > *value {
		c.reset = true
	}
	c.last = *value
	c.count++
}

func (c counters) summarize(coverage string, samples int) CounterSummary {
	if c.reset {
		return CounterSummary{Status: CounterReset}
	}
	out := CounterSummary{Status: availability(coverage, samples, c.count)}
	if out.Status == Complete {
		delta := c.last - c.first
		out.Delta = &delta
	}
	return out
}
