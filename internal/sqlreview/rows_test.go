package sqlreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAffectedRows(t *testing.T) {
	zero := int64(0)
	s := Step{Name: "retry", SQL: "update t set x=1;", ExpectedRows: &zero, Check: "SELECT 1", Expected: "1"}
	r := Result{Input: Input{Question: "Retry?", Limits: "fixture", Steps: []Step{s}}, Actual: []string{"1"}}
	if ok, err := r.Matches(); ok || err == nil {
		t.Fatal("missing tag passed")
	}
	r.CommandTags = map[string]string{"retry": "UPDATE 0"}
	if ok, err := r.Matches(); !ok || err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"", "DELETE 0", "UPDATE -1", "UPDATE 00", "UPDATE 0\nUPDATE 0", "UPDATE 9223372036854775808", "UPDATE 0 "} {
		r.CommandTags["retry"] = tag
		if ok, err := r.Matches(); ok || err == nil {
			t.Fatal("accepted", tag)
		}
	}
	r.CommandTags["retry"] = "UPDATE 2"
	if ok, err := r.Matches(); ok || err != nil {
		t.Fatal("expected mismatch", err)
	}
	var b strings.Builder
	if Render(&b, r, "passed", "170007") == nil {
		t.Fatal("rendered false pass")
	}
	if err := Render(&b, r, "failed", "170007"); err != nil || !strings.Contains(b.String(), "First mismatch at step 1") || !strings.Contains(b.String(), "Rows expected: 0; observed: 2 (PostgreSQL: UPDATE 2)") {
		t.Fatal(err, b.String())
	}
	old := string(r.Input.Spec())
	r.Input.Steps[0].ExpectedRows = nil
	if old == string(r.Input.Spec()) {
		t.Fatal("expectation not bound to spec")
	}
	if _, err := r.Matches(); err == nil {
		t.Fatal("unexpected tag accepted")
	}
}

func TestCountedStatements(t *testing.T) {
	for _, sql := range []string{"SELECT 1", "DELETE FROM t; UPDATE t SET x=1", "DELETE FROM t RETURNING id", "WITH q AS (SELECT 1) DELETE FROM t", "UPDATE t SET x=:v", "UPDATE t SET x=1;;"} {
		if operation(sql) != "" {
			t.Fatal("accepted", sql)
		}
	}
	if operation(" delete\nFROM t;\n") != "DELETE" {
		t.Fatal("missing DELETE")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "input.json")
	for _, n := range []string{"null", "-1", "1.5", "false", "0"} {
		doc := `{"question":"Q","limits":"L","steps":[{"name":"retry","sql":"DELETE FROM t;","check":"SELECT 1","expected":"1","expected_rows":` + n + `}]}`
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		in, err := ReadScenario(path)
		if (err == nil) != (n == "0") {
			t.Fatal(n, err)
		}
		if n == "0" && in.Steps[0].ExpectedRows == nil {
			t.Fatal("lost explicit zero")
		}
	}
}
