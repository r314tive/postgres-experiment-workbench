package sqlreview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func assessmentPlan(sql string) Plan {
	one := int64(1)
	return Plan{"cutoff": {Question: "Keep ID 2?", Limits: "two rows", Steps: []Step{
		{Name: "Seed", SQL: "CREATE TABLE t(id int); INSERT INTO t VALUES (1),(2)", Check: "SELECT count(*) FROM t", Expected: "2"},
		{Name: "Apply", SQL: sql, Source: &Source{File: "delete.sql", Digest: evidence.DigestBytes([]byte(sql))},
			Check: "SELECT ARRAY(SELECT id FROM t ORDER BY id)", Expected: "{2}", ExpectedRows: &one},
	}}}
}

func assessmentTrial(batch string, p Plan, value, tag, status string) Trials {
	in := p["cutoff"]
	in.TrialBinding = p.Binding(batch, "cutoff")
	return Trials{"cutoff": {Version: "160015", Arch: "arm64", Commit: strings.Repeat("a", 40), Status: status,
		Result: Result{Input: in, Actual: []string{"2", value}, CommandTags: map[string]string{"Apply": tag},
			Conditions: &Conditions{Setup: evidence.DigestBytes([]byte("setup")), Settings: evidence.DigestBytes([]byte("MDY"))}}}}
}

func TestAssessObservations(t *testing.T) {
	const sql = "DELETE FROM t WHERE id < 2"
	batch := evidence.DigestBytes([]byte("run"))
	recorded := assessmentPlan(sql)
	trials := assessmentTrial(batch, recorded, "{2}", "DELETE 1", "passed")
	before, _ := json.Marshal(trials)
	local := assessmentPlan(sql)
	two := int64(2)
	local["cutoff"].Steps[1].ExpectedRows = &two
	local["cutoff"].Steps[1].Expected = "{}"
	a, err := trials.Assess(batch, local)
	if err != nil || !a.Changed || len(a.Differences) != 2 || !strings.Contains(a.String(), `rows expected "DELETE 2", observed "DELETE 1"`) {
		t.Fatal(err, a)
	}
	after, _ := json.Marshal(trials)
	if string(before) != string(after) || recorded.Compare(local) == nil || two != 2 {
		t.Fatal("assessment changed the archive or the local plan")
	}
	failed := assessmentTrial(batch, local, "{2}", "DELETE 1", "failed")
	a, err = failed.Assess(batch, recorded)
	if err != nil || !a.Changed || len(a.Differences)+len(a.FailedOutsideChecks) != 0 || failed.Status() != "failed" {
		t.Fatal("a local match must not rewrite a recorded failure", err, a)
	}
	outside := assessmentTrial(batch, recorded, "{2}", "DELETE 1", "failed")
	a, err = outside.Assess(batch, recorded)
	if err != nil || a.Changed || len(a.FailedOutsideChecks) != 1 {
		t.Fatal("lost unrelated failure", err, a)
	}
	delete(trials["cutoff"].Result.CommandTags, "Apply")
	if _, err := trials.Assess(batch, local); err == nil {
		t.Fatal("accepted incomplete observations")
	}
}

func TestAssessmentFirstDifference(t *testing.T) {
	prefix := strings.Repeat("ø", 120)
	a := Assessment{Differences: []Difference{
		{"early", 1, "apply", "value", prefix + "7", prefix + "9"},
		{"early", 1, "apply", "rows", "UPDATE 2", "UPDATE 3"},
		{"early", 2, "retry", "value", "7", "9"},
		{"late", 1, "apply", "lock", "blocked", "completed"},
	}}
	got := a.String()
	for _, s := range []string{
		"Differing fields: 4. Affected steps: 3. Affected trials: 2.",
		`First difference: early step 2 "apply": value mismatch at character 121.`,
		`value expected "` + prefix + `7", observed "` + prefix + `9"`,
		`late step 2 "apply": lock expected "blocked", observed "completed"`,
	} {
		if !strings.Contains(got, s) {
			t.Fatalf("missing %q in %s", s, got)
		}
	}
	if strings.Index(got, "First difference:") >= strings.Index(got, prefix) {
		t.Fatal("preview must precede the full observations")
	}
	a.Differences = a.Differences[1:2]
	if got := a.String(); got != "early step 2 \"apply\": rows expected \"UPDATE 2\", observed \"UPDATE 3\"\n" {
		t.Fatalf("single short difference: %q", got)
	}
	if (Assessment{}).String() != "" {
		t.Fatal("unexpected differences on a match")
	}
}

func TestAssessRequiresSameExperiment(t *testing.T) {
	const sql = "DELETE FROM t WHERE id < 2"
	batch := evidence.DigestBytes([]byte("run"))
	trials := assessmentTrial(batch, assessmentPlan(sql), "{2}", "DELETE 1", "passed")
	for field, change := range map[string]func(Plan){
		"seed":   func(p Plan) { p["cutoff"].Steps[0].SQL += " " },
		"file":   func(p Plan) { p["cutoff"].Steps[1].Source.File = "other.sql" },
		"inline": func(p Plan) { p["cutoff"].Steps[1].Source = nil },
		"check":  func(p Plan) { p["cutoff"].Steps[1].Check = "SELECT 2" },
		"count":  func(p Plan) { p["cutoff"].Steps[1].ExpectedRows = nil },
		"cost":   func(p Plan) { p["cutoff"].Steps[1].MeasureCost = true },
		"order":  func(p Plan) { s := p["cutoff"].Steps; s[0], s[1] = s[1], s[0] },
		"trial":  func(p Plan) { p["other"] = p["cutoff"] },
	} {
		local := assessmentPlan(sql)
		change(local)
		if err := local.validate(); err != nil {
			t.Fatalf("%s: broken test plan: %v", field, err)
		}
		if _, err := trials.Assess(batch, local); err == nil {
			t.Errorf("allowed change to %s", field)
		}
	}
}

func TestContrastRequiresOneControlledChange(t *testing.T) {
	const good = "DELETE FROM t WHERE id < 2"
	const bad = "DELETE FROM t WHERE id <= 2"
	first, second := evidence.DigestBytes([]byte("candidate")), evidence.DigestBytes([]byte("control"))
	p, q := assessmentPlan(good), assessmentPlan(bad)
	trials := assessmentTrial(first, p, "{2}", "DELETE 1", "passed")
	candidate, err := trials.Assess(first, p)
	if err != nil {
		t.Fatal(err)
	}
	control := assessmentTrial(second, q, "{}", "DELETE 2", "failed")
	c, err := control.Assess(second, q)
	if err != nil {
		t.Fatal(err)
	}
	if file, err := candidate.Contrast(c); err != nil || file != "delete.sql" || len(c.Differences) != 2 {
		t.Fatal(file, err, c)
	}
	for field, change := range map[string]func(*Assessment){
		"batch":             func(c *Assessment) { c.batch = first },
		"same SQL":          func(c *Assessment) { c.plan = assessmentPlan(good) },
		"expected":          func(c *Assessment) { c.plan["cutoff"].Steps[1].Expected = "{}" },
		"check":             func(c *Assessment) { c.plan["cutoff"].Steps[1].Check = "SELECT 2" },
		"operation":         func(c *Assessment) { c.plan = assessmentPlan("UPDATE t SET id=2") },
		"seed":              func(c *Assessment) { c.plan["cutoff"].Steps[0].SQL += " " },
		"unrelated failure": func(c *Assessment) { c.Differences[0].Index = 0 },
		"profile": func(c *Assessment) {
			c.trials["cutoff"].Result.Conditions.Setup = evidence.DigestBytes([]byte("other"))
		},
		"settings": func(c *Assessment) {
			c.trials["cutoff"].Result.Conditions.Settings = evidence.DigestBytes([]byte("DMY"))
		},
		"v2 control": func(c *Assessment) {
			v := c.trials["cutoff"]
			v.Result.Conditions = nil
			c.trials["cutoff"] = v
		},
		"postgres": func(c *Assessment) {
			v := c.trials["cutoff"]
			v.Version = "160014"
			c.trials["cutoff"] = v
		},
		"engine": func(c *Assessment) {
			v := c.trials["cutoff"]
			v.Commit = "unverified"
			c.trials["cutoff"] = v
		},
	} {
		mutant, err := assessmentTrial(second, q, "{}", "DELETE 2", "failed").Assess(second, assessmentPlan(bad))
		if err != nil {
			t.Fatal(err)
		}
		change(&mutant)
		if _, err := candidate.Contrast(mutant); err == nil {
			t.Errorf("accepted change to %s", field)
		}
	}
}
