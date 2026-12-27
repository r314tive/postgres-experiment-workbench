package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
)

func TestControlTrialScope(t *testing.T) {
	deleteStep := sqlreview.Step{Source: &sqlreview.Source{File: "delete.sql"}}
	cleanup := sqlreview.Input{Steps: []sqlreview.Step{{}, deleteStep, deleteStep}}
	plan := sqlreview.Plan{
		"before": cleanup, "boundary": cleanup, "after": cleanup,
		"unrelated": {Steps: []sqlreview.Step{{}, {Source: &sqlreview.Source{File: "update.sql"}}}},
	}
	diffs := []sqlreview.Difference{
		{Trial: "boundary", Index: 1, Field: "value"},
		{Trial: "boundary", Index: 1, Field: "rows"},
		{Trial: "boundary", Index: 2, Field: "value"},
	}
	for _, tc := range []struct {
		diffs []sqlreview.Difference
		want  string
	}{
		{diffs, "Distinguished in: boundary\nNot distinguished in: after, before\n"},
		{nil, "Not distinguished in: after, before, boundary\n"},
	} {
		var b strings.Builder
		writeControlTrials(&b, "delete.sql", plan, tc.diffs)
		if !strings.HasPrefix(b.String(), tc.want+"Scope: recorded checks only.") {
			t.Errorf("unexpected scope: %s", b.String())
		}
	}
}

func TestHandoffPreflight(t *testing.T) {
	if handoffPlatform("linux", "arm64") || handoffPlatform("darwin", "386") ||
		!handoffPlatform("darwin", "arm64") || !handoffPlatform("darwin", "amd64") {
		t.Fatal("unexpected handoff platforms")
	}
	if runtime.GOOS != "darwin" {
		err := runReview("", []string{"--handoff", "missing.json"})
		if err == nil || !strings.Contains(err.Error(), "requires macOS") {
			t.Fatalf("expected platform rejection before reading the plan, got %v", err)
		}
	}
}

func TestHandoffArchiveLabels(t *testing.T) {
	const trial = `{"question":"Q","limits":"synthetic","steps":[{"name":"Fixture","sql":"SELECT 42","check":"SELECT 42","expected":"42"}]}`
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, []byte(`{"first":`+trial+`,"second":`+trial+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		interrupt bool
	}{
		{"complete", false},
		{"second trial unavailable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second := t.TempDir(), t.TempDir()
			interrupted := errors.New("interrupted")
			calls := 0
			run := func(_ string, in sqlreview.Input, finish reviewFinish) error {
				calls++
				ws := first
				if calls == 2 {
					if tc.interrupt {
						return interrupted
					}
					ws = second
				}
				dir := filepath.Join(ws, "pack", "runs", "review")
				writeReviewRun(t, dir, in)
				return finish(ws, experimentrun.Result{RunDir: dir}, false)
			}
			out, err := studyCLICapture(t, func() error { return runHandoff("", path, run) })
			if calls != 2 || strings.Contains(out, "\nArchive:") || !strings.Contains(out, "Private trial archive: "+filepath.Join(first, "review.tar.gz")+"\n") {
				t.Fatalf("unexpected trial output (%v): %s", err, out)
			}
			if tc.interrupt {
				if !errors.Is(err, interrupted) || strings.Contains(out, "\nHandoff:") || strings.Contains(out, "Handoff archive:") || strings.Contains(out, "Recorded verdict:") {
					t.Fatalf("incomplete handoff (%v): %s", err, out)
				}
				return
			}
			if err != nil || strings.Count(out, "Private trial archive:") != 2 || strings.Count(out, "Handoff archive:") != 1 ||
				!strings.Contains(out, "Handoff: verified\nRecorded verdict: passed\n") ||
				!strings.HasSuffix(out, "Handoff archive: "+filepath.Join(first, "handoff.json")+"\n") {
				t.Fatalf("complete handoff (%v): %s", err, out)
			}
			archive := filepath.Join(first, "handoff.json")
			out, err = studyCLICapture(t, func() error { return reportHandoff([]string{archive, "--compare", path}) })
			if err != nil || !strings.Contains(out, "Handoff: verified\nDeclarations and SQL: match\nRecorded verdict: passed\n") {
				t.Fatal(err, out)
			}
			out, err = studyCLICapture(t, func() error { return reportHandoff([]string{archive, "--input"}) })
			if err != nil || !json.Valid([]byte(out)) || strings.Count(out, "\n        \"expected\": \"42\"") != 2 || strings.Contains(out, "trial_binding") {
				t.Fatal(err, out)
			}
			edited := filepath.Join(t.TempDir(), "local.json")
			if err := os.WriteFile(edited, []byte(strings.ReplaceAll(out, `"expected": "42"`, `"expected": "local-only"`)), 0600); err != nil {
				t.Fatal(err)
			}
			out, err = studyCLICapture(t, func() error { return reportHandoff([]string{archive, "--compare", edited}) })
			want := "Handoff: verified\nComparison: mismatch\nRecorded verdict: passed\nChanged fields by position (recorded step names):\n" +
				"first step 1 \"Fixture\": expected\nsecond step 1 \"Fixture\": expected"
			if out != "" || err == nil || err.Error() != want {
				t.Fatalf("mismatch: stdout %q, error %v", out, err)
			}
			out, err = studyCLICapture(t, func() error { return reportHandoff([]string{archive, "--assess", edited}) })
			if err == nil || out != "" || !strings.Contains(err.Error(), "Recorded verdict: passed") ||
				!strings.Contains(err.Error(), "Local expectations: contradicted") || strings.Count(err.Error(), `value expected "local-only", observed "42"`) != 2 {
				t.Fatalf("assessment: stdout %q, error %v", out, err)
			}
			out, err = studyCLICapture(t, func() error { return reportHandoff([]string{archive, "--assess", path}) })
			if err != nil || !strings.Contains(out, "Expectations: unchanged\nLocal expectations: match\nNegative control: not supplied") {
				t.Fatal(err, out)
			}
			for _, name := range []string{archive, "missing.json"} {
				args := []string{archive, "--assess", path, "--control", name, path}
				out, err = studyCLICapture(t, func() error { return reportHandoff(args) })
				if err == nil || out != "" || !strings.Contains(err.Error(), "Local expectations: match") ||
					!strings.Contains(err.Error(), "Negative control:") || strings.Contains(err.Error(), "Negative control: distinguished") {
					t.Fatal("invalid control", err, out)
				}
			}
		})
	}
}

func TestReplayPlanRoundTrip(t *testing.T) {
	const sql = "DELETE FROM t WHERE x > 2 AND y < 5 AND z & 1 = 0;\n"
	step := sqlreview.Step{Name: "Apply", SQL: sql, Check: "SELECT 1", Expected: "1",
		Source: &sqlreview.Source{File: "prune.sql", Digest: evidence.DigestBytes([]byte(sql))}}
	in := sqlreview.Input{Question: "Which rows?", Limits: "fixture", Steps: []sqlreview.Step{step}}
	for _, nearLimit := range []bool{false, true} {
		if nearLimit {
			for i := 1; i < 9; i++ {
				in.Steps = append(in.Steps, sqlreview.Step{
					Name: fmt.Sprintf("Step %d", i), SQL: strings.Repeat("x", 32000), Check: "SELECT 1", Expected: "1",
				})
			}
			data, _ := json.Marshal(in)
			in.Steps[8].Check += strings.Repeat(" ", sqlreview.MaxInput-len(data)-128)
		}
		if err := in.Validate(); err != nil {
			t.Fatal(err)
		}
		p := sqlreview.Plan{"cache": in}
		var out bytes.Buffer
		if err := writeReplayPlan(&out, p.Inline()); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "x > 2 AND y < 5 AND z & 1 = 0") || strings.Contains(out.String(), "prune.sql") {
			t.Fatal("SQL escaped or source retained")
		}
		path := filepath.Join(t.TempDir(), "replay.json")
		if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := sqlreview.ReadPlan(path)
		if err != nil || p.Inline().Compare(got) != nil || p.Compare(got) == nil {
			t.Fatal("replay changed SQL, declarations or file identity", err)
		}
	}
}

func TestHandoffRejectInvalid(t *testing.T) {
	for _, s := range []string{"{}", `{"format":"bad","format":"bad"}`, `{"archives":null}`, `{"archives":{},"unknown":0}`} {
		path := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadHandoff(path, &handoff{}); err == nil {
			t.Fatal("invalid envelope accepted")
		}
		for _, mode := range []string{"--compare", "--assess"} {
			out, err := studyCLICapture(t, func() error { return reportHandoff([]string{path, mode, "missing.json"}) })
			if err == nil || out != "" || strings.Contains(err.Error(), "missing.json") || strings.Contains(err.Error(), "Recorded verdict:") {
				t.Fatalf("invalid envelope compared: %v %q", err, out)
			}
		}
	}
}

// Use the guide's three-trial handoff and an independent replay.
func TestHandoffArchives(t *testing.T) {
	first, second := os.Getenv("PGWORKBENCH_TEST_HANDOFF"), os.Getenv("PGWORKBENCH_TEST_REPLAY")
	if first == "" || second == "" {
		t.Skip("set PGWORKBENCH_TEST_HANDOFF and PGWORKBENCH_TEST_REPLAY")
	}
	var replay handoff
	if _, err := loadHandoff(second, &replay); err != nil {
		t.Fatal(err)
	}
	for i, mutate := range []func(*handoff){
		func(h *handoff) { delete(h.Archives, "retention") },
		func(h *handoff) { h.Archives["retention"] = h.Archives["backfill"] },
		func(h *handoff) { h.Archives["contention"] = replay.Archives["contention"] },
		func(h *handoff) { h.Status = "failed" },
		func(h *handoff) { h.Batch = replay.Batch },
		func(h *handoff) { h.Archives["backfill"].Data[4] ^= 1 },
		func(h *handoff) {
			a := h.Archives["retention"]
			a.Data[len(a.Data)/2] ^= 1
			a.Digest = evidence.DigestBytes(a.Data)
			h.Archives["retention"] = a
		},
	} {
		var h handoff
		if _, err := loadHandoff(first, &h); err != nil {
			t.Fatal(err)
		}
		if len(h.Archives) != 3 || h.Status != "passed" || h.Batch == replay.Batch {
			t.Fatal("need the guide example and separate replay")
		}
		mutate(&h)
		data, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "changed.json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadHandoff(path, &handoff{}); err == nil {
			t.Fatal("accepted mutation", i)
		}
	}
}
