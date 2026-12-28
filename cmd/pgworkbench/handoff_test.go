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
	"github.com/r314tive/postgres-experiment-workbench/internal/runbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/runstate"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
)

func TestRegionsHandoffExample(t *testing.T) {
	const root = "../../examples/review/regions/"
	const submitted = root + "submitted/handoff.json"
	const corrected = root + "corrected/handoff.json"
	// Reading the recorded rows needs neither PostgreSQL nor the original pack.
	for _, tc := range []struct{ file, value, tag string }{
		{submitted, "101/7=5,102/2=5,102/7=7", "UPDATE 2"},
		{corrected, "101/7=88,102/2=5,102/7=7", "UPDATE 1"},
	} {
		trials, err := loadHandoff(tc.file, &handoff{})
		if err != nil {
			t.Fatal(err)
		}
		r := trials["assigned"].Result
		if trials.Status() != "passed" || len(r.Actual) != 3 || r.Actual[0] != "101/7=88,102/2=5,102/7=-" ||
			r.Actual[1] != tc.value || r.Actual[2] != tc.value || r.CommandTags["Apply"] != tc.tag || r.CommandTags["Retry"] != "UPDATE 0" {
			t.Fatalf("unexpected observations in %s: %v, %v", tc.file, r.Actual, r.CommandTags)
		}
	}
	if runtime.GOOS != "darwin" {
		return // Only macOS can resolve the file-backed plans.
	}
	assess := func(plan string, want string, changes int) assessmentSummary {
		t.Helper()
		out, err := studyCLICapture(t, func() error {
			return reportHandoff([]string{submitted, "--assess", root + "submitted/" + plan, "--json"})
		})
		var got assessmentSummary
		if (err == nil) != (want == "match") || json.Unmarshal([]byte(out), &got) != nil ||
			got.RecordedVerdict != "passed" || got.Decision != want || got.DifferingFields == nil || *got.DifferingFields != changes {
			t.Fatalf("%s: %s (%v)", plan, out, err)
		}
		return got
	}
	a, b := assess("author.json", "match", 0), assess("reviewer.json", "contradicted", 3)
	if a.HandoffDigest != b.HandoffDigest || a.LocalPlanDigest == b.LocalPlanDigest {
		t.Fatal("only the local expectations should differ")
	}
	out, err := studyCLICapture(t, func() error {
		return reportHandoff([]string{corrected, "--assess", root + "corrected/reviewer.json",
			"--control", submitted, root + "submitted/reviewer.json"})
	})
	if err != nil || !strings.Contains(out, "Negative control: distinguished") {
		t.Fatalf("%s: %v", out, err)
	}
}

func TestAssessmentSummaryKeepsRecordedFailureSeparate(t *testing.T) {
	a := sqlreview.Assessment{Changed: true}
	s := summarizeAssessment("failed", a, true)
	if s.RecordedVerdict != "failed" || s.Decision != "match" || s.DifferingFields == nil || *s.DifferingFields != 0 {
		t.Fatal(s)
	}
	a.FailedOutsideChecks = []string{"load"}
	for _, diff := range [][]sqlreview.Difference{nil, {{Field: "lock"}}} {
		a.Differences = diff
		s = summarizeAssessment("failed", a, true)
		if s.Decision != "inconclusive" || s.DifferingFields == nil || *s.DifferingFields != len(diff) {
			t.Fatal(s)
		}
	}
}

// Changing a referenced file must change the receipt, even if the two
// local plan files are byte-for-byte identical and the verdict is the same.
func TestAssessmentSnapshot(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("local SQL files are resolved on macOS")
	}
	const input = `{"privateid":{"question":"Q","limits":"test","steps":[{"name":"Secret","sql_file":"private.sql","check":"SELECT 42","expected":"42"}]}}`
	write := func(dir, file, value string) string {
		t.Helper()
		path := filepath.Join(dir, file)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	dir := t.TempDir()
	path := write(dir, "test.json", input)
	write(dir, "private.sql", "SELECT 42")
	create := func() string {
		t.Helper()
		ws := t.TempDir()
		_, err := studyCLICapture(t, func() error {
			return runHandoff("", path, func(_ string, in sqlreview.Input, finish reviewFinish) error {
				run := filepath.Join(ws, "pack", "runs", "review")
				writeReviewRun(t, run, in)
				return finish(ws, experimentrun.Result{RunDir: run}, false)
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(ws, "handoff.json")
	}
	first, second := create(), create()
	assess := func(archive, sql, doc, fields string) assessmentSummary {
		t.Helper()
		d := t.TempDir()
		write(d, "private.sql", sql)
		local := write(d, "other.json", doc)
		out, err := studyCLICapture(t, func() error {
			return reportHandoff([]string{archive, "--assess", local, "--json"})
		})
		var got assessmentSummary
		if json.Unmarshal([]byte(out), &got) != nil || (err == nil) != (fields == "") ||
			strings.Join(got.IncompatibleFields, ",") != fields || !evidence.IsDigest(got.LocalPlanDigest) ||
			!evidence.IsDigest(got.HandoffDigest) || strings.Contains(out, "private") || strings.Contains(out, "Secret") {
			t.Fatalf("receipt %+v: %s (%v)", got, out, err)
		}
		return got
	}
	a := assess(first, "SELECT 42", input, "")
	b := assess(second, "SELECT 42", "  "+input, "")
	c := assess(first, "SELECT 41", input, "sql")
	d := assess(first, "SELECT 40", input, "sql")
	if a.HandoffDigest == b.HandoffDigest || a.LocalPlanDigest != b.LocalPlanDigest ||
		a.HandoffDigest != c.HandoffDigest || c.LocalPlanDigest == d.LocalPlanDigest ||
		a.LocalPlanDigest == c.LocalPlanDigest {
		t.Fatal("assessment is not bound to both inputs")
	}
}

// Verify stage exits survive both the portable projection and its reload.
// The author expected 41 and the reviewer expects the observed 42.
func TestHandoffCompoundFailure(t *testing.T) {
	const input = `{"example":{"question":"Q","limits":"test","steps":[{"name":"Fixture","sql":"SELECT 42","check":"SELECT 42","expected":"41"}]}}`
	dir := t.TempDir()
	path, local := filepath.Join(dir, "author.json"), filepath.Join(dir, "local.json")
	for file, doc := range map[string]string{path: input, local: strings.Replace(input, "41", "42", 1)} {
		if err := os.WriteFile(file, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name                      string
		workload, scan, assertion int
	}{
		{"assertion only", 0, 0, 1}, {"also scan", 0, 1, 1}, {"also workload", 2, 0, 1},
		{"abnormal probe exit", 0, 0, 137},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			v := runstate.Verdict{Status: "failed", AssertExit: tc.assertion, ScanExit: tc.scan, WorkloadExit: tc.workload}
			out, err := studyCLICapture(t, func() error {
				return runHandoff("", path, func(_ string, in sqlreview.Input, finish reviewFinish) error {
					run := filepath.Join(ws, "pack", "runs", "review")
					writeReviewOutcome(t, run, in, v)
					return finish(ws, experimentrun.Result{RunDir: run}, false)
				})
			})
			if err == nil || !strings.Contains(out, "Recorded verdict: failed") {
				t.Fatalf("no verified failure: %v, %s", err, out)
			}
			archive := filepath.Join(ws, "handoff.json")
			for _, plan := range []string{local, path} {
				want, n := "match", 0
				if plan == path {
					want, n = "contradicted", 1
				}
				if tc.workload != 0 || tc.scan != 0 || tc.assertion != 1 {
					want = "inconclusive"
				}
				args := []string{archive, "--assess", plan}
				out, err = studyCLICapture(t, func() error { return reportHandoff(append(args, "--json")) })
				var got assessmentSummary
				if json.Unmarshal([]byte(out), &got) != nil || got.Decision != want || got.DifferingFields == nil ||
					*got.DifferingFields != n || (err == nil) != (want == "match") {
					t.Fatalf("want %s with %d differences, got %s (%v)", want, n, out, err)
				}
				out, err = studyCLICapture(t, func() error { return reportHandoff(args) })
				if (err == nil) != (want == "match") || want == "inconclusive" && !strings.Contains(err.Error(), "inconclusive") {
					t.Fatal(out, err)
				}
			}
		})
	}
}

func TestHandoffCompoundControl(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("local SQL files are resolved on macOS")
	}
	const input = `{"cutoff":{"question":"Keep the cutoff row?","limits":"synthetic","steps":[
		{"name":"Seed","sql":"CREATE TABLE t(id integer); INSERT INTO t VALUES (1), (2)","check":"SELECT count(*) FROM t","expected":"2"},
		{"name":"Purge","sql_file":"delete.sql","check":"SELECT count(*) FROM t WHERE id=2","expected":"1","expected_rows":1}]}}`
	type pair struct{ archive, plan string }
	build := func(assertion, scan, workload int, recheck bool) pair {
		t.Helper()
		dir, ws := t.TempDir(), t.TempDir()
		plan := filepath.Join(dir, "plan.json")
		stmt, tag, observed := "DELETE FROM t WHERE id < 2", "DELETE 1", "1"
		v := runstate.Verdict{Status: "passed", ScanExit: scan, WorkloadExit: workload}
		if assertion != 0 {
			stmt, tag, observed = "DELETE FROM t WHERE id <= 2", "DELETE 2", "0"
			v.AssertExit = assertion
		}
		if assertion != 0 || scan != 0 || workload != 0 {
			v.Status = "failed"
		}
		doc := input
		values := []string{"2", observed}
		if recheck {
			doc = strings.TrimSuffix(input, "]}}") + `,
				{"name":"Recheck","sql":"SELECT 1","check":"SELECT count(*) FROM t WHERE id=2","expected":"1"}]}}`
			values = append(values, observed)
		}
		for p, content := range map[string]string{plan: doc, filepath.Join(dir, "delete.sql"): stmt} {
			if err := os.WriteFile(p, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		out, err := studyCLICapture(t, func() error {
			return runHandoff("", plan, func(_ string, in sqlreview.Input, finish reviewFinish) error {
				run := filepath.Join(ws, "pack", "runs", "review")
				r := sqlreview.Result{Input: in, Actual: values, CommandTags: map[string]string{"Purge": tag}, Conditions: testConditions()}
				writeRecordedReview(t, run, r, v, strings.Repeat("a", 40))
				return finish(ws, experimentrun.Result{RunDir: run}, false)
			})
		})
		if (err == nil) != (v.Status == "passed") || !strings.Contains(out, "Recorded verdict: "+v.Status) {
			t.Fatalf("handoff: %s (%v)", out, err)
		}
		return pair{filepath.Join(ws, "handoff.json"), plan}
	}
	base, mutant := build(0, 0, 0, false), build(1, 0, 0, false)
	for _, tc := range []struct {
		name string
		a, b pair
		want string
	}{
		{"assertion only", base, mutant, "distinguished"},
		{"control scan", base, build(1, 1, 0, false), "inconclusive"},
		{"control workload", base, build(1, 0, 2, false), "inconclusive"},
		{"abnormal probe exit", base, build(137, 0, 0, false), "inconclusive"},
		{"candidate scan", build(0, 1, 0, false), mutant, "inconclusive"},
		{"later mismatch", build(0, 0, 0, true), build(1, 0, 0, true), "not comparable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := studyCLICapture(t, func() error {
				return reportHandoff([]string{tc.a.archive, "--assess", tc.a.plan, "--control", tc.b.archive, tc.b.plan})
			})
			if err != nil {
				out += err.Error()
			}
			if (err == nil) != (tc.want == "distinguished") ||
				!strings.Contains(out, "Negative control: "+tc.want) ||
				!strings.Contains(out, "DELETE 2") ||
				tc.want != "distinguished" && strings.Contains(out, "Distinguished in:") ||
				tc.want == "not comparable" && !strings.Contains(out, `step 3 "Recheck": value expected "1", observed "0"`) {
				t.Fatal(out)
			}
		})
	}
}

// Both archives must answer their local plans independently before the
// control check. A v2 record from another build needs a new measurement,
// not just a matching binary or a new format label.
func TestControlConditions(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("local SQL files are resolved on macOS")
	}
	type sample struct{ archive, path string }
	makeSample := func(format string, mutation bool, last *sqlreview.Conditions) sample {
		t.Helper()
		base := t.TempDir()
		path := filepath.Join(base, "plan.json")
		sql, tag, observed := "DELETE FROM t WHERE k < 2", "DELETE 0", "1"
		status, exit := "passed", 0
		if mutation {
			sql, tag, observed = "DELETE FROM t WHERE k <= 2", "DELETE 1", "0"
			status, exit = "failed", 1
		}
		const trial = `{"question":"Keep key 2?","limits":"test","steps":[
			{"name":"Seed","sql":"CREATE TABLE t(k int); INSERT INTO t VALUES (2)","check":"SELECT k FROM t","expected":"2"},
			{"name":"Drop","sql_file":"prune.sql","check":"SELECT count(*) FROM t","expected":"1","expected_rows":0}]}`
		if err := os.WriteFile(path, []byte(`{"first":`+trial+`,"last":`+trial+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, "prune.sql"), []byte(sql), 0600); err != nil {
			t.Fatal(err)
		}
		p, err := sqlreview.ReadPlan(path)
		if err != nil {
			t.Fatal(err)
		}
		h := handoff{Format: format, Batch: evidence.DigestBytes([]byte(base)), Archives: map[string]archivedTrial{}, Status: status}
		for _, id := range p.IDs() {
			in := p[id]
			in.TrialBinding = p.Binding(h.Batch, id)
			c, commit := testConditions(), strings.Repeat("a", 40)
			if id == "last" {
				c = last
			}
			if format == portableV2Format {
				c, commit = nil, strings.Repeat("b", 40)
			}
			result := sqlreview.Result{Input: in, Actual: []string{"2", observed}, CommandTags: map[string]string{"Drop": tag}, Conditions: c}
			dir := filepath.Join(base, id, "review")
			writeRecordedReview(t, dir, result, runstate.Verdict{Status: status, AssertExit: exit}, commit)
			src := filepath.Join(base, id+".tar.gz")
			if _, err := runbundle.Create(filepath.Dir(dir), dir, src); err != nil {
				t.Fatal(err)
			}
			buf, _, err := portableReview(src)
			if err != nil {
				t.Fatal(err)
			}
			h.Archives[id] = archivedTrial{Digest: evidence.DigestBytes(buf), Data: buf}
		}
		archive := filepath.Join(base, "handoff.json")
		b, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(archive, b, 0600); err != nil {
			t.Fatal(err)
		}
		return sample{archive, path}
	}
	base, mutant := makeSample(handoffFormat, false, testConditions()), makeSample(handoffFormat, true, testConditions())
	oldBase, oldMutant := makeSample(portableV2Format, false, nil), makeSample(portableV2Format, true, nil)
	other := testConditions()
	other.Settings = evidence.DigestBytes([]byte("DMY"))
	for _, tc := range []struct {
		a, b sample
		want string
	}{
		{base, mutant, ""},
		{base, makeSample(handoffFormat, true, other), "last: different review conditions (setup changed: false, session settings changed: true)"},
		{base, oldMutant, "missing review conditions"},
		{oldBase, mutant, "missing review conditions"},
		{oldBase, oldMutant, "missing review conditions"},
	} {
		out, err := studyCLICapture(t, func() error {
			return reportHandoff([]string{tc.a.archive, "--assess", tc.a.path, "--control", tc.b.archive, tc.b.path})
		})
		if tc.want == "" {
			if err != nil || !strings.Contains(out, "Negative control: distinguished") {
				t.Fatal(out, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "Negative control: not comparable") || !strings.Contains(err.Error(), tc.want) ||
			!strings.Contains(err.Error(), "Local expectations: match") || !strings.Contains(err.Error(), "Local expectations: contradicted") {
			t.Errorf("want %q: %s (%v)", tc.want, out, err)
		}
	}
}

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
			if err != nil || !strings.Contains(out, "without --assess") || !strings.Contains(out, "Expectations: unchanged\nLocal expectations: match\nNegative control: not supplied") {
				t.Fatal(err, out)
			}
			other := filepath.Join(t.TempDir(), "changed.json")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(other, bytes.ReplaceAll(original, []byte("SELECT 42"), []byte("SELECT 41")), 0600); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(archive)
			if err != nil {
				t.Fatal(err)
			}
			downgrade := filepath.Join(t.TempDir(), "downgraded.json")
			if err := os.WriteFile(downgrade, bytes.Replace(raw, []byte(handoffFormat), []byte(portableV2Format), 1), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadHandoff(downgrade, &handoff{}); err == nil || !strings.Contains(err.Error(), "conditions") {
				t.Fatalf("relabelled v3: %v", err)
			}
			digests := map[string]bool{}
			for _, check := range []struct {
				plan, decision string
				count          int
			}{{path, "match", 0}, {edited, "contradicted", 2}, {other, "not_comparable", -1}} {
				out, err = studyCLICapture(t, func() error { return reportHandoff([]string{archive, "--assess", check.plan, "--json"}) })
				var got struct {
					Format      string   `json:"format"`
					Verdict     string   `json:"recorded_verdict"`
					Decision    string   `json:"decision"`
					Differences *int     `json:"differing_fields"`
					Handoff     string   `json:"handoff_digest"`
					Plan        string   `json:"local_plan_digest"`
					Fields      []string `json:"incompatible_fields"`
				}
				if json.Unmarshal([]byte(out), &got) != nil || got.Format != "pgworkbench-review-assessment-v1" ||
					got.Verdict != "passed" || got.Decision != check.decision || (err == nil) != (check.decision == "match") ||
					(got.Differences == nil) != (check.count < 0) || got.Differences != nil && *got.Differences != check.count ||
					got.Handoff != evidence.DigestBytes(raw) || !evidence.IsDigest(got.Plan) || digests[got.Plan] ||
					strings.Contains(out, "local-only") || strings.Contains(out, "SELECT") || strings.Contains(out, "Fixture") || strings.Contains(out, "first") {
					t.Fatalf("assessment %s: %q, %v", check.decision, out, err)
				}
				digests[got.Plan] = true
				wantFields := ""
				if check.plan == other {
					wantFields = "check,sql"
				}
				if strings.Join(got.Fields, ",") != wantFields {
					t.Fatalf("incompatible fields: %v, want %s", got.Fields, wantFields)
				}
			}
			out, err = studyCLICapture(t, func() error { return reportHandoff([]string{archive, "--assess", "missing.json", "--json"}) })
			if err == nil || out != "" {
				t.Fatal("invalid plan produced a decision", err, out)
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
		stdout, failure := studyCLICapture(t, func() error { return reportHandoff([]string{path, "--assess", "missing.json", "--json"}) })
		if failure == nil || stdout != "" || strings.Contains(failure.Error(), "missing.json") {
			t.Fatal("invalid envelope yielded an assessment", failure, stdout)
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
