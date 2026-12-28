package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParallelAppendExample(t *testing.T) {
	const plan = "../../research/review-bench/parallel-append/plan.json"
	var out strings.Builder
	if err := reportQueryCoverage(&out, []string{"--explain", plan, "--node", "1.1.1.1.2", "--json"}); err != nil {
		t.Fatal(err)
	}
	var result map[string]string
	if err := json.Unmarshal([]byte(out.String()), &result); err != nil {
		t.Fatal(err)
	}
	if result["relation"] != "part1" || result["executed"] != "yes" || result["worker"] != "unknown" {
		t.Fatalf("the same plan has both a worker and a leader trace: %s", out.String())
	}
}

func TestDetachedPlanCoverage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	data := []byte(`[{"Plan":{"Node Type":"Result","Actual Loops":1,"Actual Rows":0}}]`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--explain", path, "--node", "1"}
	var out strings.Builder
	if err := reportQueryCoverage(&out, args); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Executed: yes", "Worker executed this node: unknown", "unverified", "No SQL run"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q: %s", want, out.String())
		}
	}
	out.Reset()
	if err := reportQueryCoverage(&out, append(args, "--json")); err != nil {
		t.Fatal(err)
	}
	var result map[string]string
	if err := json.Unmarshal([]byte(out.String()), &result); err != nil || result["source"] != "unverified-explain" ||
		result["sha256"] != fmt.Sprintf("%x", sha256.Sum256(data)) || result["worker"] != "unknown" {
		t.Fatalf("%s: %v", out.String(), err)
	}
	for _, bad := range [][]string{nil, args[:2], append(args, "--archive"), {"--explain", dir, "--node", "1"}, {"--explain", path, "--node", "1.1"}} {
		out.Reset()
		if err := reportQueryCoverage(&out, bad); err == nil || out.Len() != 0 {
			t.Errorf("unexpected result for %q: %v %s", bad, err, out.String())
		}
	}
}

func TestDetachedPlanConditions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	write := func(plan string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(plan), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`[{"Plan":{"Node Type":"Append","Plans":[
		{"Node Type":"Index Scan","Alias":"local_alias","Relation Name":"t","Actual Loops":1,
		 "Filter":"(k <= 8)","Index Cond":"(k > 0)"},
		{"Node Type":"Seq Scan","Alias":"other","Filter":"(k > 120)","Actual Loops":0}
	]}}]`)
	run := func(node string, flags ...string) (string, error) {
		var b strings.Builder
		err := reportQueryCoverage(&b, append([]string{"--explain", path, "--node", node}, flags...))
		return b.String(), err
	}
	for _, flags := range [][]string{nil, {"--json"}} {
		got, err := run("1.1", flags...)
		if err != nil || strings.Contains(got, "local_alias") || strings.Contains(got, "(k ") {
			t.Fatalf("default: %s %v", got, err)
		}
	}
	got, err := run("1.1", "--show-conditions")
	if err != nil || !strings.Contains(got, `Alias: "local_alias"`) ||
		!strings.Contains(got, `Filter: "(k <= 8)"`) || !strings.Contains(got, `Index Cond: "(k > 0)"`) ||
		strings.Contains(got, "(k > 120)") || !strings.Contains(got, "Executed: yes") {
		t.Fatalf("selected node: %s %v", got, err)
	}
	got, err = run("1.2", "--show-conditions", "--json")
	var row struct {
		Alias, Executed string
		Conditions      []struct{ Field, Expression string }
	}
	if err != nil || json.Unmarshal([]byte(got), &row) != nil || row.Executed != "no" || row.Alias != "other" ||
		len(row.Conditions) != 1 || row.Conditions[0].Field != "Filter" || row.Conditions[0].Expression != "(k > 120)" {
		t.Fatalf("unexecuted node: %s %v", got, err)
	}
	got, err = run("1", "--show-conditions")
	if err != nil || !strings.Contains(got, "No listed conditions") || strings.Contains(got, "(k ") {
		t.Fatalf("parent: %s %v", got, err)
	}
	for _, flags := range [][]string{{"--show-conditions", "--show-conditions"}, {"--other", "--json"}} {
		if got, err := run("1", flags...); err == nil || got != "" {
			t.Fatalf("unexpected flags: %s %v", got, err)
		}
	}
	write(`[{"Plan":{"Node Type":"Result","Filter":true}}]`)
	if got, err := run("1", "--show-conditions"); err == nil || got != "" {
		t.Fatalf("invalid condition: %s %v", got, err)
	}
}

func TestQueryArgs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "example.sql")
	if err := os.WriteFile(file, []byte("SELECT 1;\n"), 0600); err != nil {
		t.Fatal(err)
	}
	in, asJSON, err := queryInput([]string{"--json", file, "--expect", ""})
	if err != nil || !asJSON || in.Expected == nil || *in.Expected != "" || in.WorkMemKB[0] != 4096 {
		t.Fatalf("defaults: %+v %v %v", in, asJSON, err)
	}
	in, asJSON, err = queryInput([]string{file, "--expect=--json", "--json"})
	if err != nil || !asJSON || in.Expected == nil || *in.Expected != "--json" {
		t.Fatalf("literal option: %+v %v %v", in, asJSON, err)
	}
	for _, args := range [][]string{
		{file, "--expect", "--json"}, {file, "--expect", "--work-mem"}, {file, "--expect=a", "--expect=b"},
		nil, {file, file}, {file, "--foo"}, {file, "--work-mem"}, {file, "--expect"}, {file, "--json", "--json"},
		{file, "--expect", "a", "--expect", "b"}, {file, "--work-mem", "64kB", "--work-mem", "2MB"},
		{file, "--work-mem", "64kB,64kB"}, {file, "--work-mem", ""}, {file, "--runtime", "docker"},
		{filepath.Dir(file)},
	} {
		if _, _, err := queryInput(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestQueryReportRequiresVerifiedArchive(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "bad.tar.gz")
	if err := os.WriteFile(file, []byte("not an archive"), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "report.html")
	if err := reportQueryArchive([]string{"--archive", file, out}); err == nil {
		t.Fatal("accepted invalid archive")
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatal("published output before verification")
	}
}

func TestQueryEnvironment(t *testing.T) {
	t.Setenv("PGHOSTADDR", "192.0.2.1")
	t.Setenv("POSTGRES_PASSWORD", "ambient")
	t.Setenv("POSTGRES_DB", "postgres")
	t.Setenv("PGSERVICE", "service")
	t.Setenv("PGOPTIONS", "-c work_mem=1GB")
	t.Setenv("EXPERIMENT_RUN_ID", "ambient")
	env, err := isolatedEnv("/pack", "/tools")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range env {
		if strings.HasPrefix(line, "PGHOSTADDR=") || strings.HasPrefix(line, "PGSERVICE=") || strings.HasPrefix(line, "PGOPTIONS=") ||
			line == "POSTGRES_DB=postgres" || strings.HasSuffix(line, "=ambient") {
			t.Fatalf("inherited %s", line)
		}
	}
}
