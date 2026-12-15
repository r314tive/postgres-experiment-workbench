package querycheck

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestBoundedProbePipe(t *testing.T) {
	dst := &limitedBuffer{limit: 4}
	n, err := io.Copy(dst, io.LimitReader(strings.NewReader("unbounded"), 9))
	if err != nil || n != 9 || !dst.exceeded || dst.buf.String() != "unbo" {
		t.Fatalf("unexpected capture %d %v %+v", n, err, dst)
	}
}

func TestInputContract(t *testing.T) {
	for _, sql := range []string{"", "SELECT 1; SELECT 2", "DROP TABLE smoke.items", "SELECT 1\n\\quit", "select \x00", "select " + strings.Repeat("x", MaxSQL)} {
		if _, err := New(sql, nil, "4MB"); err == nil {
			t.Errorf("accepted invalid SQL %q", sql[:min(len(sql), 64)])
		}
	}
	for _, mem := range []string{"", "1kB", "63KB", "65MB", "4MB,4096kB", "4MB,8MB,16MB", "4MB;", "4GB"} {
		if _, err := New("select 1", nil, mem); err == nil {
			t.Errorf("accepted memory %q", mem)
		}
	}
	value := "an expected value with ' quotes and $VARS"
	in, err := New(" WiTH t AS (SELECT 'unique_literal') SELECT * FROM t; ", &value, "64kB,64MB")
	if err != nil || in.WorkMemKB[1] != 65536 {
		t.Fatalf("invalid input: %+v %v", in, err)
	}
	for _, s := range []string{string(in.Spec()), program("/test", in)} {
		if strings.Contains(s, value) || strings.Contains(s, "unique_literal") {
			t.Fatal("user input in command text")
		}
	}
	first := evidence.DigestBytes(in.Spec())
	in.Expected = nil
	if first == evidence.DigestBytes(in.Spec()) {
		t.Fatal("expectation not bound to spec")
	}
}

func TestEvidenceContract(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	expected := ""
	in, _ := New("SELECT ''", &expected, "4MB")
	plan := json.RawMessage(`[{"Plan":{"Node Type":"Result","Plan Rows":1,"Actual Rows":1,"Actual Loops":1,"Shared Hit Blocks":0,"Shared Read Blocks":0,"Temp Read Blocks":0,"Temp Written Blocks":0,"WAL Bytes":0},"Execution Time":0.015}]`)
	r := Result{Input: in, Observations: []Observation{{WorkMemKB: 4096, Plan: plan}}}
	valid, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	check := func(data []byte, want bool) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, Path), data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); (err == nil) != want {
			t.Fatalf("want valid=%v: %s (%v)", want, data, err)
		}
	}
	check(valid, true)
	check(bytes.Replace(valid, []byte(`"Plan":`), []byte(`"Settings":{"work_mem":"64kB"},"Plan":`), 1), false)
	for from, to := range map[string]string{
		`"value":"",`: "", `"value":""`: `"value":"1"`, `"value":"","work_mem`: `"value":null,"work_mem`,
		`"work_mem_kb":4096`: `"work_mem_kb":64`, `"Actual Rows":1`: `"Actual Rows":0`,
		`"Actual Loops":1`: `"Actual Loops":1,"Actual Loops":1`, `"Temp Read Blocks":0`: `"Temp Read Blocks":null`,
	} {
		check(bytes.Replace(valid, []byte(from), []byte(to), 1), false)
	}
	r.Observations[0].Value = "other"
	r.Failure = r.mismatch()
	failed, _ := json.Marshal(r)
	check(failed, true)
	r.Input.Expected = nil
	r.Input.WorkMemKB = append(r.Input.WorkMemKB, 64)
	r.Failure = "execution error: " + partialFailure + "division by zero"
	partial, _ := json.Marshal(r)
	check(partial, true)
	if c, err := Compare(r); err != nil || c != nil {
		t.Fatalf("partial results should have no comparison: %+v %v", c, err)
	}
	check(bytes.Replace(partial, []byte(`"work_mem_kb":4096`), []byte(`"work_mem_kb":64`), 1), false)
	check(bytes.Replace(partial, []byte(`"Actual Rows":1`), []byte(`"Actual Rows":0`), 1), false)
	check(bytes.Replace(partial, []byte(r.Failure), nil, 1), false)
	r.Observations = append(r.Observations, Observation{WorkMemKB: 64, Plan: plan})
	if r.mismatch() == "" {
		t.Fatal("settings disagree but check passed")
	}
	r.Failure = r.mismatch()
	failed, _ = json.Marshal(r)
	check(failed, true)
}
