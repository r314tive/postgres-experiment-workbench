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
