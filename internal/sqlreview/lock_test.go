package sqlreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmptyLockRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.json")
	doc := `{"question":"Q","limits":"L","steps":[{"name":"test","sql":"UPDATE t SET x=1","check":"SELECT 1","expected":"1","expect_lock":""}]}`
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadScenario(path); err == nil {
		t.Fatal("empty lock request silently disabled")
	}
}

func TestLockEvidence(t *testing.T) {
	one := int64(1)
	step := Step{Name: "writer", SQL: "UPDATE t SET x=1;", Check: "SELECT 1", Expected: "1", ExpectedRows: &one, ProbeSQL: "UPDATE t SET x=2", ExpectLock: "blocked"}
	edge := LockEvidence{Holder: 1, Probe: 2, Observer: 3, ProbeState: "active", WaitType: "Lock", Blockers: "{1}", Outcome: "blocked", Order: afterRelease, HolderTag: "UPDATE 1", ProbeTag: "UPDATE 1", Commit: "COMMIT", Rollback: "ROLLBACK"}
	r := Result{Input: Input{Question: "wait?", Limits: "fixture", Steps: []Step{step}}, Actual: []string{"1"}, CommandTags: map[string]string{"writer": "UPDATE 1"}, Locks: map[string]LockEvidence{"writer": edge}}
	if ok, err := r.Matches(); !ok || err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*LockEvidence){
		func(e *LockEvidence) { e.Blockers = "{42}" },
		func(e *LockEvidence) { e.Probe = e.Observer },
		func(e *LockEvidence) { e.Order = beforeRelease },
		func(e *LockEvidence) { e.Rollback = "COMMIT" },
		func(e *LockEvidence) { e.ProbeTag = "UPDATE 0" },
		func(e *LockEvidence) { e.Commit = "" },
		func(e *LockEvidence) { e.WaitType = "" },
		func(e *LockEvidence) { e.ProbeState = "idle" },
	} {
		bad := edge
		change(&bad)
		r.Locks["writer"] = bad
		if ok, err := r.Matches(); ok || err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	delete(r.Locks, "writer")
	if ok, err := r.Matches(); ok || err == nil {
		t.Fatal("missing evidence passed")
	}
	r.Locks["writer"] = edge
	old := string(r.Input.Spec())
	r.Input.Steps[0].ExpectLock = "independent"
	if old == string(r.Input.Spec()) {
		t.Fatal("unbound expectation")
	}
	if ok, err := r.Matches(); ok || err != nil {
		t.Fatal("expected a valid mismatch", err)
	}
	var report strings.Builder
	if err := Render(&report, r, "failed", "170007"); err != nil || !strings.Contains(report.String(), "pg_blocking_pids(2) = {1}") {
		t.Fatal(err, report.String())
	}
	report.Reset()
	Trial{Result: r, Status: "failed"}.writeSummary(&report, "contention")
	if !strings.Contains(report.String(), "probes mismatch") ||
		!strings.Contains(report.String(), "probe blocked (expected independent) (rolled back)") {
		t.Fatal(report.String())
	}
	control := edge
	control.Blockers = "{}"
	control.Outcome = "independent"
	control.Order = beforeRelease
	control.ProbeState = "idle in transaction"
	control.WaitType = "Client"
	r.Locks["writer"] = control
	if ok, err := r.Matches(); !ok || err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "DELETE FROM t", "UPDATE t SET x=1; COMMIT;", "UPDATE t SET x=1 RETURNING x"} {
		r.Input.Steps[0].ProbeSQL = bad
		if r.Input.Validate() == nil {
			t.Fatal("accepted", bad)
		}
	}
}
