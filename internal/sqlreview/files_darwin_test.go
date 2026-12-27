package sqlreview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestCostSources(t *testing.T) {
	in, err := ReadScenario("../../examples/review/backfill-cost.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := in.CompareSources("../../examples/review/backfill-rows.json"); err == nil {
		t.Fatal("removed cost declaration matched")
	}
	if _, err := ReadScenario("../../examples/review/locks.json"); err != nil {
		t.Fatal(err)
	}
}

func TestBackfillPreservesManualLabel(t *testing.T) {
	const dir = "../../examples/review/"
	plan, err := ReadPlan(dir + "handoff.json")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]Input{"handoff": plan["backfill"]}
	for _, file := range []string{"backfill-rows.json", "backfill-cost.json"} {
		in, err := ReadScenario(dir + file)
		if err != nil {
			t.Fatal(err)
		}
		cases[file] = in
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			// A seed of ('Sam','sam') cannot distinguish WHERE label IS NULL
			// from WHERE label IS DISTINCT FROM lower(raw).
			if len(in.Steps) != 3 {
				t.Fatal("expected seed, apply and repeat")
			}
			for _, row := range []string{"'Sam','Custom'", "(4,NULL,NULL)", "(5,NULL,'Manual')"} {
				if !strings.Contains(in.Steps[0].SQL, row) {
					t.Fatalf("missing seed case %s", row)
				}
			}
			r := Result{
				Input:       in,
				Actual:      []string{"1=-,2=-,3=Custom,4=-,5=Manual", "1=ada,2=lin,3=Custom,4=-,5=Manual", "1=ada,2=lin,3=Custom,4=-,5=Manual"},
				CommandTags: map[string]string{"Apply": "UPDATE 2", "Repeat": "UPDATE 0"},
			}
			for i := range in.Steps {
				if !r.stepMatches(i) {
					t.Fatalf("rejected expected state at step %d", i+1)
				}
			}
			// WHERE label IS NULL also rewrites the row with no source on retry.
			r.CommandTags["Repeat"] = "UPDATE 1"
			if r.stepMatches(2) {
				t.Fatal("accepted a redundant retry")
			}
			r.CommandTags["Repeat"] = "UPDATE 0"
			// IS DISTINCT FROM lower(raw) writes four rows, then zero.
			// The retry must still expose the overwritten label.
			r.CommandTags["Apply"] = "UPDATE 4"
			if r.stepMatches(1) {
				t.Fatal("accepted an extra write")
			}
			r.Actual[1], r.Actual[2] = "1=ada,2=lin,3=sam,4=-,5=-", "1=ada,2=lin,3=sam,4=-,5=-"
			if r.stepMatches(1) || r.stepMatches(2) {
				t.Fatal("accepted overwritten manual label")
			}
		})
	}
}

func TestBackfillLabelOwnership(t *testing.T) {
	plan, err := ReadPlan("../../examples/review/handoff.json")
	if err != nil {
		t.Fatal(err)
	}
	const original = "1=ada,2=lin,3=Custom,4=-,5=Manual"
	const swapped = "1=lin,2=ada,3=Custom,4=-,5=Manual"
	r := Result{
		Input:       plan["backfill"],
		Actual:      []string{"1=-,2=-,3=Custom,4=-,5=Manual", original, original},
		CommandTags: map[string]string{"Apply": "UPDATE 2", "Repeat": "UPDATE 0"},
	}
	// Both runs are idempotent and preserve the same set of labels.
	// Only the association between each ID and its label distinguishes them.
	for _, i := range []int{1, 2} {
		if r.Input.Steps[i].Expected != original {
			t.Fatalf("unexpected reference labels at step %d", i+1)
		}
		for _, expected := range []string{original, swapped} {
			r.Input.Steps[i].Expected = expected
			for _, observed := range []string{original, swapped} {
				r.Actual[i] = observed
				if r.stepMatches(i) != (observed == expected) {
					t.Fatalf("step %d: expected %q, observed %q", i+1, expected, observed)
				}
			}
		}
	}
}

func TestFileSnapshot(t *testing.T) {
	dir := t.TempDir()
	scenario := filepath.Join(dir, "case.json")
	file := filepath.Join(dir, "migration.sql")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const doc = `{"question":"Q","limits":"L","steps":[{"name":"first","sql_file":"migration.sql","check":"SELECT 1","expected":"1"},{"name":"repeat","sql_file":"migration.sql","check":"SELECT 1","expected":"1"}]}`
	const sql = "SELECT 'α';\n"
	write(scenario, doc)
	write(file, sql)
	in, err := ReadScenario(scenario)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.CompareSources(scenario); err != nil {
		t.Fatal(err)
	}
	for _, s := range in.Steps {
		if s.SQL != sql || s.Source == nil || s.Source.Digest != evidence.DigestBytes([]byte(sql)) {
			t.Fatal(s)
		}
	}
	for _, changed := range []string{strings.Replace(doc, `"expected":"1"`, `"expected":"2"`, 1), strings.Replace(doc, `"sql_file"`, `"sql":"SELECT 1","sql_file"`, 1)} {
		write(scenario, changed)
		if in.CompareSources(scenario) == nil {
			t.Fatal("accepted changed declaration")
		}
	}
	write(scenario, doc)
	write(file, strings.TrimSuffix(sql, "\n"))
	if in.CompareSources(scenario) == nil {
		t.Fatal("missed newline change")
	}
	write(file, sql)
	write(scenario, strings.Replace(doc, `"sql_file"`, `"SQL_FILE":"other.sql","sql_file"`, 1))
	if in.CompareSources(scenario) == nil {
		t.Fatal("accepted ambiguous path")
	}
	write(scenario, doc)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if in.CompareSources(scenario) == nil {
		t.Fatal("missed deletion")
	}
	// Probe consumes the archived snapshot without reopening migration.sql.
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(dir, "snapshot.json")
	write(snapshot, string(data))
	replay, err := ReadInput(snapshot)
	if err != nil || replay.Steps[0].SQL != sql {
		t.Fatal(err)
	}
	if _, err := ReadScenario(snapshot); err == nil {
		t.Fatal("accepted injected provenance")
	}
	in.Steps[0].SQL = "SELECT 0;"
	if in.Validate() == nil {
		t.Fatal("accepted tampered bytes")
	}
	in.Steps[0].Source.Digest = evidence.DigestBytes([]byte(in.Steps[0].SQL))
	if in.Validate() == nil {
		t.Fatal("accepted inconsistent snapshots")
	}
}

func TestUnsafeSQLFiles(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "real.sql")
	if err := os.WriteFile(target, []byte("SELECT 1;"), 0600); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"parent": outside, "leaf.sql": target} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(target, filepath.Join(dir, "hard.sql")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "case.json")
	for _, name := range []string{"../real.sql", target, "parent/real.sql", "leaf.sql", "hard.sql", "./x.sql", "a//x.sql", ".secret.sql", "x.txt", ""} {
		doc := `{"question":"Q","limits":"L","steps":[{"name":"test","sql_file":"` + name + `","check":"SELECT 1","expected":"1"}]}`
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadScenario(path); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}
