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
	if err != nil || len(c.Findings) != 2 || c.Findings[0].Kind != "operator" || c.Findings[0].Node != "1.1" ||
		c.Findings[1].Kind != "storage" || !strings.Contains(c.Findings[1].Text, "At 64 kB, Sort used external merge") {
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

func TestUnpairedStorageKeepsItsOwnPathAndSetting(t *testing.T) {
	left := planNode{Kind: "Group", Loops: "1", Children: []planNode{
		{Kind: "Sort", Loops: "1", Sort: "external merge", SpaceType: "Disk", SpaceUsed: "144"},
		{Kind: "Hash", Loops: "0", Batches: "8"},
	}}
	right := planNode{Kind: "Aggregate", Strategy: "Hashed", Loops: "1", DiskUsage: "512", AggBatches: "5"}
	c := comparePlans(renderResult(), left, right)
	if len(c.Findings) != 3 || c.Findings[1].Node != "1.1" || !strings.Contains(c.Findings[1].Text, "At 64 kB, Sort used external merge (disk, 144 kB)") ||
		c.Findings[2].Node != "1" || !strings.Contains(c.Findings[2].Text, "At 16384 kB, Aggregate (Hashed) used 512 kB on disk (5 hash batches)") {
		t.Fatalf("unexpected pairing or setting: %+v", c)
	}
	c = &Comparison{FromKB: 64, ToKB: 16384}
	for range 15 {
		c.add("rows", "1", "different counts")
	}
	c.walk("1", left, right)
	if len(c.Findings) != 12 || c.Omitted != 6 || c.Findings[9].Kind != "operator" || c.Findings[11].Kind != "storage" {
		t.Fatalf("important findings crowded out: %+v", c)
	}
}

func TestComparisonUsesNumericRowCounts(t *testing.T) {
	r := renderResult()
	r.Observations[1].Plan = json.RawMessage(strings.ReplaceAll(renderPlan, `"Actual Rows":30`, `"Actual Rows":30.000`))
	if c, err := Compare(r); err != nil || len(c.Findings) != 1 || c.Findings[0].Kind != "unchanged" {
		t.Fatalf("equivalent counts: %+v %v", c, err)
	}
	r.Observations[1].Plan = json.RawMessage(strings.Replace(renderPlan, `"Actual Rows":30`, `"Actual Rows":30.000000000000000001`, 1))
	if c, err := Compare(r); err != nil || c.Findings[0].Kind != "rows" {
		t.Fatalf("lost fractional rows: %+v %v", c, err)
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
