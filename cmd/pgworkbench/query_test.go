package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
