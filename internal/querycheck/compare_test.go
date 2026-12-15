package querycheck

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestComparisonUsesRootCountersAndLocalSort(t *testing.T) {
	r := renderResult()
	r.Observations[1].Plan = json.RawMessage(strings.NewReplacer(
		`"Temp Read Blocks":7`, `"Temp Read Blocks":0`, `"Temp Written Blocks":8`, `"Temp Written Blocks":0`,
		`"WAL Bytes":0`, `"WAL Bytes":9007199254740993`).Replace(string(r.Observations[1].Plan)))
	c, err := Compare(r)
	if err != nil {
		t.Fatal(err)
	}
	if c.FromKB != 64 || c.ToKB != 16384 || !c.SameResult || len(c.Findings) != 3 {
		t.Fatalf("comparison: %+v", c)
	}
	if f := c.Findings[0]; f.Node != "1" || f.Kind != "temp" || !strings.Contains(f.Text, "written: 8 → 0") {
		t.Errorf("double-counted temp: %+v", f)
	}
	if f := c.Findings[1]; !strings.Contains(f.Text, "9007199254740993") {
		t.Errorf("lost precision: %+v", f)
	}
	if f := c.Findings[2]; f.Node != "1.1" || f.Kind != "sort" || !strings.Contains(f.Text, "disk, 128 kB") || !strings.Contains(f.Text, "memory, 128 kB") {
		t.Errorf("bad sort: %+v", f)
	}
	renderBoth(t, r, "What changed", "Temporary blocks read:", "Sort: external merge")
}

func TestComparisonBoundaries(t *testing.T) {
	r := renderResult()
	r.Observations[1].Plan = json.RawMessage(strings.Replace(renderPlan, "3.140", "0.001", 1))
	c, err := Compare(r)
	if err != nil || len(c.Findings) != 1 || c.Findings[0].Kind != "unchanged" {
		t.Fatalf("time alone: %+v %v", c, err)
	}
	r.Observations[1].Value = "other"
	r.Failure = r.mismatch()
	c, err = Compare(r)
	if err != nil || c.SameResult || c.Findings[0].Kind != "result" {
		t.Fatalf("different answers: %+v %v", c, err)
	}
	r.Input.WorkMemKB = r.Input.WorkMemKB[:1]
	r.Observations = r.Observations[:1]
	r.Failure = ""
	if c, err = Compare(r); err != nil || c != nil {
		t.Fatalf("single: %+v %v", c, err)
	}
	r.Observations = nil
	r.Failure = "execution error: expected one row"
	if c, err = Compare(r); err != nil || c != nil {
		t.Fatalf("no plan: %+v %v", c, err)
	}
}

func TestPlanMatchingStopsAtChangedSubtree(t *testing.T) {
	r := renderResult()
	r.Observations[1].Plan = json.RawMessage(strings.Replace(string(r.Observations[1].Plan), `"Node Type":"Sort"`, `"Node Type":"Hash"`, 1))
	c, err := Compare(r)
	if err != nil || len(c.Findings) != 1 || c.Findings[0].Kind != "operator" || c.Findings[0].Node != "1.1" {
		t.Fatalf("mismatched branches: %+v %v", c, err)
	}
	r.Observations[1].Plan = json.RawMessage(strings.Replace(renderPlan, "items_pkey", "other_idx", 1))
	c, err = Compare(r)
	if err != nil || len(c.Findings) != 1 || c.Findings[0].Node != "1.1.1" || !strings.Contains(c.Findings[0].Text, "other_idx") {
		t.Fatalf("index change: %+v %v", c, err)
	}
	r.Observations[1].Plan = json.RawMessage(strings.Replace(renderPlan, "items_pkey", "<script>alert(1)</script>", 1))
	_, html := renderBoth(t, r)
	if strings.Contains(html, "<script>") {
		t.Fatal("unescaped index name in change list")
	}
}

func TestPlanCountersAreExact(t *testing.T) {
	for _, pair := range [][2]string{
		{`"Actual Rows":1`, `"Actual Rows":1.000000000000000001`},
		{`"WAL Bytes":0`, `"WAL Bytes":0.5`},
		{`"Sort Space Used":128`, `"Sort Space Used":null`},
		{`"Sort Space Used":128`, `"Sort Space Used":-1`},
		{`"Sort Space Type":"Disk"`, `"Sort Space Type":"other"`},
		{`"Disk Usage":24`, `"Hash Batches":"2"`},
		{`"Index Name":"items_pkey"`, `"Alias":null`},
	} {
		r := renderResult()
		r.Observations[0].Plan = json.RawMessage(strings.Replace(renderPlan, pair[0], pair[1], 1))
		if _, err := Compare(r); err == nil {
			t.Errorf("accepted %s", pair[1])
		}
	}
	r := renderResult()
	r.Observations[1].Plan = json.RawMessage(strings.Replace(renderPlan, `"Actual Rows":30`, `"Actual Rows":30.50`, 1))
	if c, err := Compare(r); err != nil || c.Findings[0].Kind != "rows" {
		t.Fatalf("fractional per-loop row counts: %+v %v", c, err)
	}
}
