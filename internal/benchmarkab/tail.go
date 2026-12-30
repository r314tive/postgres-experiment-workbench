package benchmarkab

import (
	"fmt"
	"io"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/pgbenchresult"
)

// Only populated from series checked against their raw logs. This is a
// descriptive statistic, separate from the protocol's primary metric.
type trialTail struct {
	medianUS float64
	minN     int64
	trials   int
}

func verifiedTail(series benchmarkrun.Series) *trialTail {
	values := make([]float64, 0, len(series.Trials))
	var minN int64
	for _, trial := range series.Trials {
		log := trial.TransactionLog
		if trial.Status != "passed" || log == nil || log.Sampled || log.SampleRate != 1 ||
			log.Failed != 0 || log.Skipped != 0 || log.LatencyUS == nil || log.LatencyUS.N <= 0 ||
			log.LatencyUS.N != log.Completed || log.Completed != log.Logged {
			return nil
		}
		if minN == 0 || log.Completed < minN {
			minN = log.Completed
		}
		values = append(values, log.LatencyUS.P99)
	}
	median, err := pgbenchresult.PercentileType7(values, .5)
	if err != nil {
		return nil
	}
	return &trialTail{medianUS: median, minN: minN, trials: len(values)}
}

func renderVerifiedDecision(w io.Writer, v VerifyResult) error {
	r := v.Result
	if r == nil {
		return nil
	}
	if _, err := fmt.Fprintf(w, "Performance decision=%s qualification=%s\n", r.Decision, r.Qualification.Assessment.Status); err != nil {
		return err
	}
	a, b := v.baselineTail, v.candidateTail
	if a == nil || b == nil || a.trials != b.trials || a.trials != len(r.Blocks) {
		return nil
	}
	_, err := fmt.Fprintf(w, "Descriptive median of trial p99 latencies (us, lower is better): baseline=%.6g candidate=%.6g (%d trials per arm, minimum %d transactions per trial)\n", a.medianUS, b.medianUS, a.trials, min(a.minN, b.minN))
	return err
}
