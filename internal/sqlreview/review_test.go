package sqlreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewMissingEvidence(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, actual := range []string{"null", "[null]", "[]", `["1","1"]`} {
		data := `{"input":{"question":"one?","limits":"fixture","steps":[{"name":"one","sql":"SELECT 1;","check":"SELECT 1","expected":"1"}]},"actual":` + actual + "}"
		if err := os.WriteFile(filepath.Join(dir, Path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil {
			t.Fatalf("accepted actual=%s", actual)
		}
	}
}

func TestReview(t *testing.T) {
	r := Result{Input: Input{Question: "Are rows preserved?", Limits: "fixture only", Steps: []Step{{Name: "count", SQL: "SELECT 1;", Check: "SELECT 1", Expected: "1"}}}, Actual: []string{"1"}}
	if ok, err := r.Matches(); !ok || err != nil {
		t.Fatal(err)
	}
	before := string(r.Input.Spec())
	r.Input.Steps[0].Expected = "2"
	if before == string(r.Input.Spec()) {
		t.Fatal("unbound expectation")
	}
	var b strings.Builder
	if err := Render(&b, r, "passed", "170007"); err == nil || b.Len() != 0 {
		t.Fatal("published false pass")
	}
	if err := Render(&b, r, "failed", "170007"); err != nil || !strings.Contains(b.String(), "MISMATCH") || !strings.Contains(b.String(), `Observed: "1"`) {
		t.Fatal(err, b.String())
	}
	r.Actual = nil
	if ok, err := r.Matches(); ok || err == nil {
		t.Fatal("missing data accepted")
	}
	for _, sql := range []string{"", `\i file`, "SELECT 1\x00"} {
		r.Input.Steps[0].SQL = sql
		if r.Input.Validate() == nil {
			t.Fatal("accepted", sql)
		}
	}
}
