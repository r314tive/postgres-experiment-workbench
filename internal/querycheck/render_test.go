package querycheck

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

const renderPlan = `[{"Execution Time":3.140,"Plan":{
"Node Type":"Aggregate","Plan Rows":1,"Actual Rows":1,"Actual Loops":1,
"Shared Hit Blocks":23,"Shared Read Blocks":0,"Temp Read Blocks":7,"Temp Written Blocks":8,"WAL Bytes":0,
"Peak Memory Usage":72,"Disk Usage":24,"Plans":[{
"Node Type":"Sort","Plan Rows":20,"Actual Rows":30,"Actual Loops":2,
"Shared Hit Blocks":23,"Shared Read Blocks":0,"Temp Read Blocks":7,"Temp Written Blocks":8,"WAL Bytes":0,
"Sort Method":"external merge","Sort Space Type":"Disk","Sort Space Used":128,"Plans":[{
"Node Type":"Index Scan","Index Name":"items_pkey","Relation Name":"items",
"Plan Rows":20,"Actual Rows":30,"Actual Loops":2,
"Shared Hit Blocks":23,"Shared Read Blocks":0,"Temp Read Blocks":0,"Temp Written Blocks":0,"WAL Bytes":0
}]}]}}]`

func renderResult() Result {
	expected := "10000"
	second := strings.NewReplacer("external merge", "quicksort", `"Disk"`, `"Memory"`, "3.140", "1.618").Replace(renderPlan)
	return Result{
		Input: Input{SQL: "SELECT count(*) FROM smoke.items", Expected: &expected, WorkMemKB: []int{64, 16384}},
		Observations: []Observation{
			{Value: "10000", WorkMemKB: 64, Plan: json.RawMessage(renderPlan)},
			{Value: "10000", WorkMemKB: 16384, Plan: json.RawMessage(second)},
		},
	}
}

func renderBoth(t *testing.T, r Result, want ...string) (string, string) {
	t.Helper()
	var md, html strings.Builder
	if err := RenderMarkdown(&md, r); err != nil {
		t.Fatal(err)
	}
	if err := RenderHTML(&html, r, "PostgreSQL 17.7"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html.String(), "PostgreSQL 17.7") {
		t.Fatal("missing server version")
	}
	for _, text := range want {
		if !strings.Contains(md.String(), text) || !strings.Contains(html.String(), text) {
			t.Errorf("missing %q in Markdown or HTML", text)
		}
	}
	return md.String(), html.String()
}

func TestRenderQueryPlans(t *testing.T) {
	md, html := renderBoth(t, renderResult(), "Matched expected value", "10000",
		"64 kB", "16384 kB", "3.140 ms", "1.618 ms", "1.1.1", "Index Scan using items_pkey on items",
		"external merge, Disk 128 kB", "quicksort, Memory 128 kB", "Peak memory 72 kB, Disk 24 kB",
		"Estimated rows", "Actual rows", "Loops", "WAL bytes", "diagnostic, not a benchmark", "twice")
	if !strings.Contains(md, "| 20 | 30 | 2 | 23 / 0 | 7 / 8 | 0 |") ||
		!strings.Contains(html, "<td>20</td><td>30</td><td>2</td><td>23 / 0</td>") {
		t.Fatal("lost node counters or per-loop row counts")
	}
	if !strings.Contains(html, "default-src 'none'") || strings.Contains(html, "<script") || strings.Contains(html, "://") ||
		strings.Contains(html, "url(") || strings.Contains(html, " src=") || strings.Contains(html, " href=") {
		t.Fatal("expected a standalone, script-free HTML document")
	}
	if strings.Count(html, "<section>") != 3 || strings.Count(html, `<div class="scroll"><table`) != 3 {
		t.Fatal("expected separate scroll containers for the summary and each plan")
	}
}

func TestRenderQueryOutcomes(t *testing.T) {
	r := renderResult()
	r.Observations[1].Value = ""
	r.Failure = r.mismatch()
	md, html := renderBoth(t, r, "Failed", "unexpected result at 16384kB")
	if !strings.Contains(md, `""`) || !strings.Contains(html, `&#34;&#34;`) {
		t.Fatal("empty observed string was lost")
	}
	r.Input.Expected = nil
	r.Failure = r.mismatch()
	renderBoth(t, r, "Not specified", "results differ across work_mem settings")
	r.Observations = nil
	r.Failure = "execution error: bad SQL"
	md, html = renderBoth(t, r, "execution error: bad SQL", "No observation was recorded.")
	if strings.Contains(md+html, "Execution time") {
		t.Fatal("invented a plan for a failed execution")
	}
}

func TestRenderQueryEscapesSuppliedText(t *testing.T) {
	r := renderResult()
	payload := "```\n<script>alert(1)</script> | </code>"
	r.Input.SQL = "SELECT '\n" + payload + "'"
	r.Input.Expected = &payload
	for i := range r.Observations {
		r.Observations[i].Value = payload
		r.Observations[i].Plan = json.RawMessage(strings.ReplaceAll(renderPlan, "items_pkey", "a|`<img src=x>"))
	}
	md, html := renderBoth(t, r)
	if strings.Contains(html, "<script>") || strings.Contains(html, "<img") || !strings.Contains(html, "&lt;script&gt;") {
		t.Fatal("HTML failed to escape SQL, result or index name")
	}
	if !strings.Contains(md, "````sql\n"+r.Input.SQL+"\n````\n") || !strings.Contains(md, "a\\|`<img") {
		t.Fatal("unsafe SQL fence or Markdown table cell")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestRenderQueryErrors(t *testing.T) {
	for _, render := range []func(io.Writer, Result) error{RenderMarkdown, func(w io.Writer, r Result) error { return RenderHTML(w, r, "") }} {
		r := renderResult()
		if err := render(failingWriter{}, r); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("writer: %v", err)
		}
		r.Observations[0].Plan = json.RawMessage("[]")
		if err := render(io.Discard, r); err == nil {
			t.Fatal("accepted invalid plan")
		}
	}
}
