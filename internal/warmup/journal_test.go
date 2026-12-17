package warmup

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
)

func journalFixture(t *testing.T) (string, runartifact.Env, record) {
	t.Helper()
	dir, m, r := recordFixture(t)
	m["experiment_spec_id"] = ID
	m["experiment_spec_digest"] = evidence.DigestBytes(r.Policy.Spec())
	r.SchemaVersion = Schema
	s := snapshotFixture()
	journal := []Checkpoint{}
	for i, name := range []string{beforeWarmup, afterWarmup, afterMeasurement} {
		journal = append(journal, Checkpoint{
			Phase: name, ElapsedNS: []int64{1000000, 3100000000, 5200000000}[i],
			Snapshot: s, Digest: s.Digest(), GuardOK: true,
		})
	}
	r.Journal = &journal
	return dir, m, r
}

func TestJournalValidatesSeedAndAllIntervals(t *testing.T) {
	dir, m, r := journalFixture(t)
	writeRecord(t, dir, r)
	o, err := Load(dir, m)
	if err != nil || o.Dataset == nil || o.Dataset.Status != "unchanged" || o.Result == nil {
		t.Fatalf("replay %+v: %v", o, err)
	}
	if err := CheckVerdict(dir, m, "2026-03-10T00:00:05Z", 0); err != nil {
		t.Fatal(err)
	}
	(*r.Journal)[2].ElapsedNS = 6500000000
	writeRecord(t, dir, r)
	if err := CheckVerdict(dir, m, "2026-03-10T00:00:05Z", 0); err == nil {
		t.Fatal("final checkpoint later than experiment")
	}
}

func TestRejectJournalContradictions(t *testing.T) {
	for name, edit := range map[string]func(*record, runartifact.Env){
		"missing":           func(r *record, _ runartifact.Env) { r.Journal = nil },
		"skipped":           func(r *record, _ runartifact.Env) { *r.Journal = (*r.Journal)[:2] },
		"repeated":          func(r *record, _ runartifact.Env) { (*r.Journal)[2].Phase = afterWarmup },
		"out of order":      func(r *record, _ runartifact.Env) { (*r.Journal)[1].ElapsedNS = 1 },
		"short warmup":      func(r *record, _ runartifact.Env) { (*r.Journal)[1].ElapsedNS = 3e9 },
		"short measurement": func(r *record, _ runartifact.Env) { (*r.Journal)[2].ElapsedNS = 5e9 },
		"DDL":               func(r *record, _ runartifact.Env) { (*r.Journal)[2].DDL = 2 },
		"restored":          func(r *record, _ runartifact.Env) { (*r.Journal)[1].Writes = 2 },
		"guard":             func(r *record, _ runartifact.Env) { (*r.Journal)[2].GuardOK = false },
		"negative":          func(r *record, _ runartifact.Env) { (*r.Journal)[1].Writes = -1 },
		"bad hash":          func(r *record, _ runartifact.Env) { (*r.Journal)[2].Digest = evidence.DigestBytes(nil) },
		"wrong seed at every boundary": func(r *record, _ runartifact.Env) {
			for i := range *r.Journal {
				c := &(*r.Journal)[i]
				c.Snapshot.Accounts--
				c.Digest = c.Snapshot.Digest()
			}
		},
		"same counts": func(r *record, _ runartifact.Env) {
			c := &(*r.Journal)[2]
			c.Snapshot.InvariantDigest = evidence.DigestBytes(nil)
			c.Digest = c.Snapshot.Digest()
		},
		"legacy schema": func(r *record, _ runartifact.Env) { r.SchemaVersion = legacySchema; r.Journal = nil },
		"legacy spec": func(r *record, m runartifact.Env) {
			m["experiment_spec_digest"] = evidence.DigestBytes(r.Policy.spec(legacyID))
		},
		"wrong version":       func(r *record, m runartifact.Env) { m["experiment_spec_id"] = legacyID },
		"failed but measured": func(r *record, _ runartifact.Env) { r.Status = Failed },
		"ignored drift":       func(r *record, _ runartifact.Env) { r.Status = Failed; r.Trace = nil; (*r.Journal)[1].Writes = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			dir, m, r := journalFixture(t)
			edit(&r, m)
			writeRecord(t, dir, r)
			if _, err := Load(dir, m); err == nil {
				t.Fatal("accepted inconsistent journal")
			}
		})
	}
}

func TestJournalFailedPrefix(t *testing.T) {
	dir, m, r := journalFixture(t)
	r.Status, r.Trace = Failed, nil
	*r.Journal = (*r.Journal)[:2]
	(*r.Journal)[1].Writes = 2
	writeRecord(t, dir, r)
	o, err := Load(dir, m)
	if err != nil || o.Result != nil || o.Dataset == nil || o.Dataset.Status != "changed" || !slices.Equal(o.Dataset.Changes, []string{"2 committed write statements"}) {
		t.Fatalf("restored mutation: %+v %v", o, err)
	}
	if err := CheckVerdict(dir, m, "2026-03-10T00:00:04Z", 1); err != nil {
		t.Fatal(err)
	}
	*r.Journal = (*r.Journal)[:0]
	writeRecord(t, dir, r)
	o, err = Load(dir, m)
	if err != nil || o.Dataset == nil || o.Dataset.Status != "incomplete" {
		t.Fatalf("unavailable dataset: %+v %v", o, err)
	}
}

func TestGuardStopsBeforePublishing(t *testing.T) {
	for _, fail := range []string{beforeWarmup, afterWarmup, afterMeasurement} {
		var calls []string
		trace, err := guardedCollect(probePolicy(), "17.7 (Homebrew)", func(seconds int) (string, int64, error) {
			calls = append(calls, fmt.Sprint(seconds))
			raw, ns := probeSummary(seconds, 10000)
			return raw, ns, nil
		}, func(phase string) error {
			calls = append(calls, phase)
			if phase == fail {
				return fmt.Errorf("drift %s", phase)
			}
			return nil
		})
		sequence := []string{beforeWarmup, "1", "1", "1", afterWarmup, "2", afterMeasurement}
		if err == nil || !strings.Contains(err.Error(), fail) || trace.Measurement != "" || !slices.Equal(calls, sequence[:slices.Index(sequence, fail)+1]) {
			t.Errorf("%s: calls=%v, trace=%v, err=%v", fail, calls, trace, err)
		}
	}
}
