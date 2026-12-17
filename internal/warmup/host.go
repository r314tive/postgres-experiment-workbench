package warmup

import (
	"context"
	"fmt"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/hostseries"
)

type HostBookends struct {
	Before hostseries.Sample `json:"before"`
	After  hostseries.Sample `json:"after"`
}

type hostEvidence struct {
	Series   hostseries.Series `json:"series"`
	Bookends HostBookends      `json:"bookends"`
}

func sampleHost(origin time.Time, ctx context.Context, capture func(context.Context) hostseries.Reading) hostseries.Sample {
	t0 := time.Since(origin).Nanoseconds()
	r := capture(ctx)
	return hostseries.Sample{StartedNS: t0, FinishedNS: time.Since(origin).Nanoseconds(), Reading: r}
}

// Start each capture asynchronously, never delaying workload start. Stop
// closes the phase before cancelling the capture. A read that crosses the
// boundary belongs to neither phase, even if it returned usable values.
func startSampling(origin time.Time, capture func(context.Context) hostseries.Reading) func() hostseries.Phase {
	start := time.Since(origin).Nanoseconds()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []hostseries.Sample, 1)
	go func() {
		tick := time.NewTicker(hostseries.Interval)
		defer tick.Stop()
		samples := []hostseries.Sample{}
		// Cap memory and stop sampling an anomalously long phase.
		for len(samples) < int(3*time.Minute/hostseries.Interval)+1 && ctx.Err() == nil {
			samples = append(samples, sampleHost(origin, ctx, capture))
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
		done <- samples
	}()
	return func() hostseries.Phase {
		end := time.Since(origin).Nanoseconds()
		cancel()
		samples := <-done
		for len(samples) > 0 && samples[len(samples)-1].FinishedNS > end {
			samples = samples[:len(samples)-1]
		}
		return hostseries.Phase{StartedNS: start, FinishedNS: end, Samples: samples}
	}
}

// Phase intervals use the same monotonic origin as dataset checkpoints.
// Check both the timed process duration and the bracket, not just the
// labels in the supplied host record.
func verifyHost(e hostEvidence, points []Checkpoint, trace Trace) (hostseries.Summary, error) {
	host := e.Series
	measure := trace.MeasurementNS != 0
	summary, err := hostseries.Check(host, measure)
	if err != nil {
		return hostseries.Summary{}, fmt.Errorf("host series: %w", err)
	}
	var total int64
	for _, ns := range trace.WarmupNS {
		total += ns
	}
	fits := func(p hostseries.Phase, before, after, required int64) bool {
		return p.StartedNS >= before && p.FinishedNS <= after &&
			p.FinishedNS-p.StartedNS >= required
	}
	if len(points) < 2 || !fits(host.Warmup, points[0].ElapsedNS, points[1].ElapsedNS, total) {
		return hostseries.Summary{}, fmt.Errorf("host series does not cover the recorded warmup phase")
	}
	if measure && (len(points) != 3 || !fits(*host.Measure, points[1].ElapsedNS, points[2].ElapsedNS, trace.MeasurementNS)) {
		return hostseries.Summary{}, fmt.Errorf("host series does not cover the recorded measurement phase")
	}
	if host.Recovery.StartedNS < points[len(points)-1].ElapsedNS {
		return hostseries.Summary{}, fmt.Errorf("host recovery overlaps the final dataset checkpoint")
	}
	b, a := e.Bookends.Before, e.Bookends.After
	if b.StartedNS < points[0].ElapsedNS || b.FinishedNS <= b.StartedNS ||
		b.FinishedNS > host.Warmup.StartedNS || a.StartedNS < host.Recovery.FinishedNS ||
		a.FinishedNS <= a.StartedNS || a.FinishedNS > int64(3*time.Minute) {
		return hostseries.Summary{}, fmt.Errorf("host bookends do not bracket workload and recovery")
	}
	for _, sample := range []hostseries.Sample{b, a} {
		if err := sample.Reading.Validate(); err != nil {
			return hostseries.Summary{}, fmt.Errorf("host bookend: %w", err)
		}
	}
	return summary, nil
}
