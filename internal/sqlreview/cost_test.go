package sqlreview

import (
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestCostEvidence(t *testing.T) {
	zero, one, two := int64(0), int64(1), int64(2)
	apply := Step{Name: "Apply", SQL: "UPDATE t SET x=1 WHERE x IS NULL", Check: "SELECT 1", Expected: "1", ExpectedRows: &two, MeasureCost: true}
	repeat := apply
	repeat.Name, repeat.ExpectedRows = "Repeat", &zero
	in := Input{Question: "Cost?", Limits: "fixture", Steps: []Step{
		{Name: "Seed", SQL: "CREATE TABLE t(x int)", Check: "SELECT 1", Expected: "1"}, apply, repeat,
	}}
	a := walSample{System: "123", Version: "170007", Started: 1500000, Timeline: "00000001", Reset: 1, Observer: 10, Writer: 12, LSN: "A/FFFFFFFE"}
	b := a
	b.LSN = "B/2"
	c := CostEvidence{Step: 2, SQLDigest: evidence.DigestBytes([]byte(in.Steps[1].SQL)), Tag: "UPDATE 2", Before: a, After: b, Sent: 1, Received: 10, ElapsedNS: 9, WALBytes: 4}
	retry := CostEvidence{Step: 3, SQLDigest: c.SQLDigest, Tag: "UPDATE 0", Before: b, After: b, Sent: 11, Received: 12, ElapsedNS: 1}
	r := Result{Input: in, CommandTags: map[string]string{"Apply": c.Tag, "Repeat": retry.Tag}, Costs: map[string]CostEvidence{"Apply": c, "Repeat": retry}}
	for _, s := range in.Steps {
		r.Actual = append(r.Actual, s.Expected)
	}
	if ok, err := r.Matches(); !ok || err != nil {
		t.Fatal(err)
	}
	const first = "1970-01-01T00:00:01Z"
	const later = "1970-01-01T00:00:02Z"
	if r.CheckCostRun("170007", first, first) != nil || r.CheckCostRun("170007", later, later) == nil || r.CheckCostRun("160000", first, later) == nil {
		t.Fatal("wrong run binding")
	}
	var out strings.Builder
	if err := Render(&out, r, "passed", "170007"); err != nil || !strings.Contains(out.String(), "WAL 4 bytes") || !strings.Contains(out.String(), "WAL 0 bytes") {
		t.Fatal(err, out.String())
	}
	for i, change := range []func(*CostEvidence){
		func(x *CostEvidence) { x.Before = walSample{} },
		func(x *CostEvidence) { x.After.Reset++ },
		func(x *CostEvidence) { x.After.Started++ },
		func(x *CostEvidence) { x.After.Timeline = "00000002" },
		func(x *CostEvidence) { x.Before.System = "456" },
		func(x *CostEvidence) { x.After.Writer++ },
		func(x *CostEvidence) { x.After.Version = "130001" },
		func(x *CostEvidence) { x.After.LSN = "A/0" },
		func(x *CostEvidence) { x.After.LSN = "B/100000000" },
		func(x *CostEvidence) { x.Before.LSN = "0/0" },
		func(x *CostEvidence) { x.After.LSN = "B/3" },
		func(x *CostEvidence) { x.WALBytes++ },
		func(x *CostEvidence) { x.Sent = 0 },
		func(x *CostEvidence) { x.Received++; x.ElapsedNS++ },
		func(x *CostEvidence) { x.ElapsedNS++ },
		func(x *CostEvidence) { x.SQLDigest = "wrong" },
		func(x *CostEvidence) { *x = retry },
	} {
		x := c
		change(&x)
		r.Costs["Apply"] = x
		if _, err := r.Matches(); err == nil {
			t.Fatal("accepted change", i)
		}
	}
	delete(r.Costs, "Apply")
	if _, err := r.Matches(); err == nil {
		t.Fatal("missing cost")
	}
	r.Costs["Apply"] = c
	r.Actual[2] = "wrong"
	if ok, err := r.Matches(); ok || err != nil {
		t.Fatal("cost hid mismatch", err)
	}
	in.Steps[1].ExpectedRows = nil
	if in.Validate() == nil {
		t.Fatal("uncounted cost")
	}
	lock := Step{Name: "Hold", SQL: "UPDATE t SET x=1", ExpectedRows: &one, Check: "SELECT 1", Expected: "1", ProbeSQL: "UPDATE t SET x=2", ExpectLock: "blocked"}
	locks := Input{Question: "Mixed?", Limits: "fixture", Steps: []Step{lock, repeat}}
	if err := locks.Validate(); err == nil || !strings.Contains(err.Error(), "separate reviews") {
		t.Fatal(err)
	}
}
