package sqlreview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestPlanReplay(t *testing.T) {
	zero := int64(0)
	const sql = "DELETE FROM t"
	p := Plan{"backfill": {Question: "Retry?", Limits: "fixture", Steps: []Step{
		{Name: "Seed", SQL: "CREATE TABLE t(x int)", Check: "SELECT 1", Expected: "1"},
		{Name: "Apply", SQL: sql, Check: "SELECT 1", Expected: "1", MeasureCost: true, ExpectedRows: &zero, Source: &Source{File: "change.sql", Digest: evidence.DigestBytes([]byte(sql))}},
	}}}
	inline := p.Inline()
	if p.Compare(inline) == nil || p.Compare(Plan{}) == nil || p.Compare(p) != nil {
		t.Fatal("plan comparison lost trial or file identity")
	}
	if p["backfill"].Steps[1].Source == nil || inline["backfill"].Steps[1].Source != nil {
		t.Fatal("lost original provenance or retained file reference")
	}
	data, _ := json.Marshal(inline)
	file := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPlan(file)
	if err != nil || !reflect.DeepEqual(got, inline) {
		t.Fatal(err, got)
	}
	for _, bad := range []string{"{}", `{"bad/path":{}}`, `{"x":{},"x":{}}`, `{"a":null}`, strings.Replace(string(data), "measure_cost", "Measure_cost", 1)} {
		if err := os.WriteFile(file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadPlan(file); err == nil {
			t.Fatal("accepted invalid plan")
		}
	}
}

func TestHandoffBinding(t *testing.T) {
	batch := evidence.DigestBytes([]byte("batch"))
	in := Input{Question: "Boundary?", Limits: "fixture", Steps: []Step{{Name: "Apply", SQL: "SELECT 1;", Check: "SELECT 1", Expected: "1"}}}
	p := Plan{"first": in, "second": in}
	trials := Trials{}
	for id, v := range p {
		v.TrialBinding = p.Binding(batch, id)
		trials[id] = Trial{Result: Result{Input: v, Actual: []string{"1"}}, Status: "passed", Version: "170007"}
	}
	if _, err := trials.Verify(batch); err != nil {
		t.Fatal(err)
	}
	if _, err := trials.Verify(evidence.DigestBytes([]byte("other"))); err == nil {
		t.Fatal("wrong batch")
	}
	second := trials["second"]
	delete(trials, "second")
	if _, err := trials.Verify(batch); err == nil {
		t.Fatal("missing trial")
	}
	trials["second"] = trials["first"]
	if _, err := trials.Verify(batch); err == nil {
		t.Fatal("duplicate trial")
	}
	second.Result.Actual[0] = "2"
	trials["second"] = second
	if _, err := trials.Verify(batch); err == nil {
		t.Fatal("false pass")
	}
	second.Status = "failed"
	trials["second"] = second
	var b strings.Builder
	if err := trials.RenderHandoff(&b, batch); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "Expected \"1\"; observed \"2\"") || !strings.Contains(out, "Next:") || strings.Index(out, "Next:") > strings.Index(out, "## Trial:") || !strings.Contains(out, "cost not requested") {
		t.Fatal(out)
	}
}

func TestHandoffSummary(t *testing.T) {
	batch := evidence.DigestBytes([]byte("batch"))
	two, zero := int64(2), int64(0)
	in := Input{Question: "Fill once?", Limits: "fixture", Steps: []Step{
		{Name: "Seed", SQL: "SELECT 1", Check: "SELECT 1", Expected: "1"},
		{Name: "Apply", SQL: "UPDATE t SET x=1", Check: "SELECT x FROM t", Expected: "1", ExpectedRows: &two},
		{Name: "Retry", SQL: "UPDATE t SET x=1", Check: "SELECT x FROM t", Expected: "1", ExpectedRows: &zero},
	}}
	in.TrialBinding = Plan{"fill": in}.Binding(batch, "fill")
	for _, tc := range []struct {
		name, status, apply, retry, value, want string
	}{
		{"pass", "passed", "UPDATE 2", "UPDATE 0", "1", "values match; rows match"},
		{"redundant write", "failed", "UPDATE 3", "UPDATE 1", "1", "values match; rows mismatch"},
		{"wrong value", "failed", "UPDATE 2", "UPDATE 0", "2", "values mismatch; rows match"},
		{"both", "failed", "UPDATE 3", "UPDATE 0", "2", "values mismatch; rows mismatch"},
		{"other failure", "failed", "UPDATE 2", "UPDATE 0", "1", "run failed elsewhere"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Result{Input: in, Actual: []string{"1", tc.value, tc.value},
				CommandTags: map[string]string{"Apply": tc.apply, "Retry": tc.retry}}
			trials := Trials{"fill": {Result: r, Status: tc.status, Version: "170007"}}
			var b strings.Builder
			if err := trials.RenderHandoff(&b, batch); err != nil {
				t.Fatal(err)
			}
			top, _, ok := strings.Cut(b.String(), "## Trial:")
			if !ok || !strings.Contains(top, tc.want) || !strings.Contains(top, "review/artifacts/review.json") ||
				!strings.Contains(top, "probes not requested; cost not requested") {
				t.Fatal(top)
			}
			apply := strings.Index(top, "2. Apply: "+tc.apply+" (expected 2)")
			retry := strings.Index(top, "3. Retry: "+tc.retry+" (expected 0)")
			if apply < 0 || retry <= apply || strings.Contains(top, "1. Seed:") {
				t.Fatal(top)
			}
			if tc.value == "2" && (strings.Count(top, "value mismatch") != 2 ||
				strings.Count(top, "Expected \"1\"; observed \"2\"") != 1) {
				t.Fatal(top)
			}
			b.Reset()
			delete(r.CommandTags, "Retry")
			if err := trials.RenderHandoff(&b, batch); err == nil || b.Len() > 0 {
				t.Fatal("partial report for missing retry tag")
			}
		})
	}
}
