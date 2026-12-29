package sqlreview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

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

func TestCompareShowsBothPasses(t *testing.T) {
	const sql = "UPDATE contacts SET label=lower(raw) WHERE (raw IS NULL) <> (label IS NULL)"
	src := &Source{File: "backfill.sql", Digest: evidence.DigestBytes([]byte(sql))}
	two, three, zero := int64(2), int64(3), int64(0)
	step := Step{Name: "Apply", Source: src, SQL: sql, Check: "SELECT label FROM contacts WHERE id=5", Expected: "5=-", ExpectedRows: &three}
	retry := step
	retry.Name, retry.ExpectedRows = "Repeat", &zero
	seed := Step{Name: "Seed", SQL: "SELECT 1", Check: "SELECT 1", Expected: "1"}
	recorded := Plan{"backfill": {Question: "Preserve labels?", Limits: "fixture", Steps: []Step{seed, step, retry}}}
	step.Expected, retry.Expected, step.ExpectedRows = "5=Manual", "5=Manual", &two
	local := Plan{"backfill": {Question: "Preserve labels?", Limits: "fixture", Steps: []Step{seed, step, retry}}}
	want := "backfill step 3 \"Repeat\": expected"
	if err := recorded.Compare(local); err == nil || err.Error() != "backfill step 2 \"Apply\": expected, expected_rows\n"+want {
		t.Fatal(err)
	}
}

func TestCompareStepFields(t *testing.T) {
	const sql = "UPDATE t SET x=1"
	base := Step{Name: "Apply", SQL: sql, Check: "SELECT 1", Expected: "1",
		Source: &Source{File: "a.sql", Digest: evidence.DigestBytes([]byte(sql))}}
	plan := func(s Step) Plan { return Plan{"trial": {Question: "Q", Limits: "fixture", Steps: []Step{s}}} }
	zero, one := int64(0), int64(1)
	for _, tc := range []struct {
		want string
		edit func(*Step)
	}{
		{"sql", func(s *Step) {
			s.SQL += " "
			s.Source = &Source{File: "a.sql", Digest: evidence.DigestBytes([]byte(s.SQL))}
		}},
		{"sql_file", func(s *Step) { s.Source = &Source{File: "b.sql", Digest: base.Source.Digest} }},
		{"sql_file (file to inline)", func(s *Step) { s.Source = nil }},
		{"sql, sql_file (file to inline), check, expected", func(s *Step) {
			s.Source = nil
			s.SQL, s.Check, s.Expected = "UPDATE t SET x=2", "SELECT 2", "2"
		}},
		{"expected_rows", func(s *Step) { s.ExpectedRows = &zero }},
		{"expected_rows, measure_cost", func(s *Step) { s.ExpectedRows, s.MeasureCost = &one, true }},
		{"name, expected_rows, probe_sql, expect_lock", func(s *Step) {
			s.Name, s.ExpectedRows, s.ProbeSQL, s.ExpectLock = "Other", &one, "UPDATE t SET x=2", "blocked"
		}},
	} {
		other := base
		tc.edit(&other)
		if err := plan(other).validate(); err != nil {
			t.Fatal(err)
		}
		if err := plan(base).Compare(plan(other)); err == nil || err.Error() != "trial step 1 \"Apply\": "+tc.want {
			t.Errorf("%s: %v", tc.want, err)
		}
	}
}

func TestCompareTrialShapeAndOrder(t *testing.T) {
	a := Step{Name: "First", SQL: "SELECT 1", Check: "SELECT 1", Expected: "1"}
	b := Step{Name: "Second", SQL: "SELECT 2", Check: "SELECT 2", Expected: "2"}
	in := Input{Question: "Q", Limits: "fixture", Steps: []Step{a, b}}
	p := Plan{"z": in, "b": in, "a": in}
	local := Plan{"z": {Question: "Other", Limits: "other", Steps: []Step{a}},
		"a": {Question: "Q", Limits: "fixture", Steps: []Step{b, a}}, "c": in}
	want := "a step 1 \"First\": name, sql, check, expected\na step 2 \"Second\": name, sql, check, expected\n" +
		"b: missing from local plan\nz: question\nz: limits\nz: step count (recorded 2, local 1)\nc: only in local plan"
	err := p.Compare(local)
	if err == nil || err.Error() != want {
		t.Fatal(err)
	}
	fields := []string{"check", "expected", "limits", "name", "question", "sql", "steps", "trials"}
	if diff, ok := err.(*PlanMismatch); !ok || !reflect.DeepEqual(diff.Fields(), fields) {
		t.Fatalf("mismatch fields: %#v", err)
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
				strings.Count(top, "Expected \"1\"; observed \"2\"") != 2) {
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

func TestHandoffShowsWhatSurvivedEvenWhenBothPlansPass(t *testing.T) {
	two, zero := int64(2), int64(0)
	batch := evidence.DigestBytes([]byte("batch"))
	for _, value := range []string{"east/9,north/41,west/6", "east/9,north/42,west/6"} {
		in := Input{Question: "Which revisions remain?", Limits: "one batch", Steps: []Step{
			{Name: "Apply", SQL: "DELETE FROM t", Check: "SELECT ids FROM state", Expected: value, ExpectedRows: &two},
			{Name: "Repeat", SQL: "DELETE FROM t", Check: "SELECT ids FROM state", Expected: value, ExpectedRows: &zero},
		}}
		in.TrialBinding = Plan{"cache": in}.Binding(batch, "cache")
		r := Result{Input: in, Actual: []string{value, value}, CommandTags: map[string]string{"Apply": "DELETE 2", "Repeat": "DELETE 0"}}
		trials := Trials{"cache": {Result: r, Status: "passed", Version: "170007"}}
		var b strings.Builder
		if err := trials.RenderHandoff(&b, batch); err != nil {
			t.Fatal(err)
		}
		top, _, ok := strings.Cut(b.String(), "Batch: ")
		if !ok || !strings.Contains(top, "author's expectations") ||
			!strings.Contains(top, "Apply: DELETE 2 (expected 2); observed \""+value+"\"") ||
			!strings.Contains(top, "Repeat: DELETE 0 (expected 0); observed \""+value+"\"") {
			t.Fatal(top)
		}
	}
}

func TestHandoffSummaryBoundsTextButKeepsFullValues(t *testing.T) {
	batch := evidence.DigestBytes([]byte("batch"))
	prefix := strings.Repeat("界", 100)
	in := Input{Question: "Which value?", Limits: "one row", Steps: []Step{
		{Name: "Check", SQL: "SELECT 1", Check: "SELECT 1", Expected: prefix + "A"},
	}}
	in.TrialBinding = Plan{"one": in}.Binding(batch, "one")
	r := Result{Input: in, Actual: []string{prefix + "B"}}
	trials := Trials{"one": {Result: r, Status: "failed", Version: "170007"}}
	var b strings.Builder
	if err := trials.RenderHandoff(&b, batch); err != nil {
		t.Fatal(err)
	}
	top, details, ok := strings.Cut(b.String(), "Batch: ")
	if !ok || !utf8.ValidString(top) || strings.Contains(top, prefix) ||
		!strings.Contains(top, "value mismatch at character 101") || !strings.Contains(top, "truncated; see full step below") ||
		!strings.Contains(top, "界A\"; observed") || !strings.Contains(top, "界B\"") ||
		!strings.Contains(details, prefix+"A") || !strings.Contains(details, prefix+"B") {
		t.Fatal(b.String())
	}
}
