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
