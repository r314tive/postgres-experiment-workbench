package benchmarkab

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/pgbenchlog"
)

func TestVerifiedTailNeedsWholeSeries(t *testing.T) {
	trial := func(p99 float64) benchmarkrun.Trial {
		return benchmarkrun.Trial{Status: "passed", TransactionLog: &pgbenchlog.Result{SampleRate: 1, Logged: 200, Completed: 200, LatencyUS: &pgbenchlog.Distribution{N: 200, P99: p99}}}
	}
	series := benchmarkrun.Series{Trials: []benchmarkrun.Trial{trial(100), trial(1000), trial(300), trial(500)}}
	got := verifiedTail(series)
	if got == nil || got.medianUS != 400 || got.trials != 4 || got.minN != 200 {
		t.Fatal(got)
	}
	for _, mutate := range []func(*benchmarkrun.Trial){
		func(t *benchmarkrun.Trial) { t.Status = "invalid" },
		func(t *benchmarkrun.Trial) { t.TransactionLog = nil },
		func(t *benchmarkrun.Trial) { t.TransactionLog.Sampled = true },
		func(t *benchmarkrun.Trial) { t.TransactionLog.LatencyUS = nil },
		func(t *benchmarkrun.Trial) { t.TransactionLog.Completed-- },
		func(t *benchmarkrun.Trial) { t.TransactionLog.Skipped++ },
	} {
		series.Trials[0] = trial(100)
		mutate(&series.Trials[0])
		if verifiedTail(series) != nil {
			t.Fatal("partial population")
		}
	}
}
func TestVerifyRenderingSeparatesArtifactAndPerformance(t *testing.T) {
	r := Result{Decision: "inconclusive", Blocks: make([]Block, 10)}
	r.Qualification.Assessment.Status = "unqualified"
	r.Analysis.Decision = "improved"
	v := VerifyResult{Result: &r, Valid: true}
	before, _ := json.Marshal(v)
	v.baselineTail = &trialTail{6000, 3200, 10}
	v.candidateTail = &trialTail{8000, 3200, 10}
	after, _ := json.Marshal(v)
	if !bytes.Equal(before, after) {
		t.Fatal("changed verification JSON")
	}
	var b bytes.Buffer
	if err := RenderVerify(&b, v); err != nil || !strings.Contains(b.String(), "decision=inconclusive qualification=unqualified") || strings.Contains(b.String(), "improved") || !strings.Contains(b.String(), "baseline=6000 candidate=8000") {
		t.Fatal(b.String(), err)
	}
	v.Issues = []string{"digest mismatch"}
	b.Reset()
	if err := RenderVerify(&b, v); err != nil || strings.Contains(b.String(), "decision=") || strings.Contains(b.String(), "p99") {
		t.Fatal(b.String(), err)
	}
}
