package warmup

import (
	"context"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/hostseries"
)

func hostFixture() *hostEvidence {
	const ms = int64(time.Millisecond)
	return &hostEvidence{
		Series: hostseries.Series{
			Warmup:   hostseries.Phase{StartedNS: 3 * ms, FinishedNS: 3070 * ms, Samples: []hostseries.Sample{}},
			Measure:  &hostseries.Phase{StartedNS: 3102 * ms, FinishedNS: 5140 * ms, Samples: []hostseries.Sample{}},
			Recovery: &hostseries.Phase{StartedNS: 5202 * ms, FinishedNS: 7205 * ms, Samples: []hostseries.Sample{}},
		},
		Bookends: HostBookends{
			Before: hostseries.Sample{StartedNS: 1 * ms, FinishedNS: 2 * ms},
			After:  hostseries.Sample{StartedNS: 7206 * ms, FinishedNS: 7208 * ms},
		},
	}
}

func TestWarmupHostEvidence(t *testing.T) {
	dir, m, r := journalFixture(t)
	m["experiment_spec_id"], m["experiment_spec_digest"] = HostID, evidence.DigestBytes(r.Policy.HostSpec())
	r.SchemaVersion, r.Host = hostSchema, hostFixture()
	writeRecord(t, dir, r)
	o, err := Load(dir, m)
	if err != nil || o.Result == nil || o.Host == nil || o.HostBookends == nil ||
		o.Host.Recovery.Coverage != hostseries.Incomplete || o.Host.Warmup.Load1.Max != nil {
		t.Fatalf("replay %+v: %v", o, err)
	}
	for stamp, valid := range map[string]bool{"2026-03-10T00:00:07Z": true, "2026-03-10T00:00:06Z": false} {
		if err := CheckVerdict(dir, m, stamp, 0); (err == nil) != valid {
			t.Fatalf("finish %s: %v", stamp, err)
		}
	}
	r.Status, r.Trace, r.Host = Failed, nil, nil
	writeRecord(t, dir, r)
	if o, err = Load(dir, m); err != nil || o.Host != nil || o.Result != nil {
		t.Fatalf("failed replay %+v: %v", o, err)
	}
}

func TestWarmupRejectsDisplacedHostCoverage(t *testing.T) {
	for name, edit := range map[string]func(*record){
		"missing":                    func(r *record) { r.Host = nil },
		"downgrade":                  func(r *record) { r.SchemaVersion = Schema },
		"early":                      func(r *record) { r.Host.Series.Warmup.StartedNS = 0 },
		"short":                      func(r *record) { r.Host.Series.Warmup.FinishedNS -= int64(100 * time.Millisecond) },
		"measure after checkpoint":   func(r *record) { r.Host.Series.Measure.FinishedNS += int64(100 * time.Millisecond) },
		"absent measure":             func(r *record) { r.Host.Series.Measure = nil },
		"recovery during checkpoint": func(r *record) { r.Host.Series.Recovery.StartedNS -= int64(time.Millisecond) * 10 },
		"bad baseline":               func(r *record) { r.Host.Bookends.Before.FinishedNS += int64(10 * time.Millisecond) },
		"bad final":                  func(r *record) { r.Host.Bookends.After.StartedNS -= int64(time.Millisecond) * 5 },
		"failed with observations":   func(r *record) { r.Trace, r.Status = nil, Failed },
	} {
		t.Run(name, func(t *testing.T) {
			dir, m, r := journalFixture(t)
			m["experiment_spec_id"], m["experiment_spec_digest"] = HostID, evidence.DigestBytes(r.Policy.HostSpec())
			r.SchemaVersion, r.Host = hostSchema, hostFixture()
			edit(&r)
			writeRecord(t, dir, r)
			if _, err := Load(dir, m); err == nil {
				t.Fatal("accepted inconsistent host evidence")
			}
		})
	}
}

func TestWarmupSamplingDiscardsReadAcrossBoundary(t *testing.T) {
	started := make(chan struct{})
	stop := startSampling(time.Now().Add(-time.Second), func(ctx context.Context) hostseries.Reading {
		close(started)
		<-ctx.Done()
		zero := 0.0
		return hostseries.Reading{Load1: &zero}
	})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("sampler did not start")
	}
	p := stop()
	if p.FinishedNS <= p.StartedNS || p.Samples == nil || len(p.Samples) != 0 {
		t.Fatalf("sample leaked across phase boundary: %+v", p)
	}
}
