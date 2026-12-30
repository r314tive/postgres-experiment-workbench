package querycheck

import (
	"fmt"
	"strings"
	"testing"
)

func gatherTrace(kind string, loops, launched int, scan string) []byte {
	return []byte(fmt.Sprintf(`[{"Plan":{"Node Type":%q,"Actual Loops":%d,
 "Workers Planned":2,"Workers Launched":%d,"Plans":[
 {"Node Type":"Seq Scan","Parent Relationship":"Outer","Relation Name":"events",%s}]}}]`, kind, loops, launched, scan))
}

func TestWorkerCoverage(t *testing.T) {
	const detail = `"Actual Loops":1,"Actual Rows":0,"Workers":[{"Worker Number":0,"Actual Loops":1,"Actual Rows":0}]`
	const plain = `"Actual Loops":1`
	for _, tc := range []struct {
		name               string
		loops, launched    int
		scan, node, worker string
	}{
		{"zero rows still executed", 1, 1, detail, "yes", "yes"},
		{"no workers", 1, 0, plain, "yes", "no"},
		{"launched without attribution", 1, 1, plain, "yes", "unknown"},
		{"last launch only", 2, 0, plain, "yes", "unknown"},
		{"earlier worker observed", 2, 0, detail, "yes", "yes"},
		{"never executed", 1, 2, `"Actual Loops":0`, "no", "no"},
		{"other worker data", 1, 1, `"Actual Loops":1,"Workers":[{"Worker Number":0,"Sort Space Used":32}]`, "yes", "unknown"},
		{"second worker", 1, 2, `"Actual Loops":2,"Workers":[{"Worker Number":0,"Actual Loops":0},{"Worker Number":1,"Actual Loops":2}]`, "yes", "yes"},
	} {
		for _, kind := range []string{"Gather", "Gather Merge"} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				got, err := InspectCoverage(gatherTrace(kind, tc.loops, tc.launched, tc.scan), "1.1")
				if err != nil || got.Executed != tc.node || got.Worker != tc.worker || got.Reason == "" || got.Node != "Seq Scan" || got.GatherPath != "1" {
					t.Fatalf("%+v %v", got, err)
				}
			})
		}
	}
}

func TestWorkerCoverageSelectedGather(t *testing.T) {
	for _, kind := range []string{"Gather", "Gather Merge"} {
		for _, bad := range [][]byte{
			gatherTrace(kind, 0, 1, `"Actual Loops":0`),
			gatherTrace(kind, 1, 3, `"Actual Loops":1`),
		} {
			if _, err := InspectCoverage(bad, "1"); err == nil {
				t.Errorf("accepted inconsistent %s", bad)
			}
		}
		got, err := InspectCoverage(gatherTrace(kind, 1, 1, `"Actual Loops":1`), "1")
		if err != nil || got.Executed != "yes" || got.Worker != "unknown" || got.GatherPath != "" {
			t.Errorf("%s: %+v %v", kind, got, err)
		}
	}
}

func TestWorkerCoverageUnusedSlots(t *testing.T) {
	for _, suffix := range []string{"", `,"Actual Loops":0`} {
		for _, id := range []int{1, 2} {
			scan := fmt.Sprintf(`"Actual Loops":1,"Workers":[{"Worker Number":%d%s}]`, id, suffix)
			got, err := InspectCoverage(gatherTrace("Gather", 1, 1, scan), "1.1")
			if id == 2 && err == nil {
				t.Errorf("accepted a slot outside Workers Planned: %s", scan)
			}
			if id == 1 && (err != nil || got.Worker != "unknown") {
				t.Errorf("unused but planned: %+v %v", got, err)
			}
		}
	}
}

func TestWorkerCoverageSingleCopy(t *testing.T) {
	// Non-verbose PG17: a launched worker executes the only copy.
	// An empty Workers list is also possible when the leader ran it.
	const plan = `[{"Plan":{"Node Type":"Gather","Actual Loops":1,
 "Single Copy":true,"Workers Planned":1,"Workers Launched":1,"Plans":[
 {"Node Type":"Seq Scan","Parent Relationship":"Outer","Parallel Aware":false,
 "Actual Rows":15,"Actual Loops":1,"Workers":[]}]}}]`
	for _, tc := range []struct{ from, to, want string }{
		{"", "", "yes"},
		{`"Single Copy":true`, `"Single Copy":false`, "unknown"},
		{`"Single Copy":true,`, "", "unknown"},
		{`"Single Copy":true`, `"Single Copy":"true"`, "unknown"},
		{`"Workers Launched":1`, `"Workers Launched":0`, "no"},
		{`"Workers Launched":1,`, "", "unknown"},
		{`"Workers Planned":1,`, "", "unknown"},
		{`"Actual Loops":1`, `"Actual Loops":2`, "unknown"},
		{`"Gather"`, `"Gather Merge"`, "unknown"},
		{`"Seq Scan"`, `"Custom Scan"`, "unknown"},
		{`"Outer"`, `"InitPlan"`, "unknown"},
		{`"Outer"`, `"SubPlan"`, "unknown"},
		{`"Parallel Aware":false`, `"Parallel Aware":true`, "unknown"},
		{`"Actual Rows":15,"Actual Loops":1`, `"Actual Rows":0,"Actual Loops":0`, "no"},
		{`"Actual Rows":15,"Actual Loops":1`, `"Actual Rows":0,"Actual Loops":1`, "yes"},
		{`"Actual Rows":15,"Actual Loops":1`, `"Actual Rows":15,"Actual Loops":2`, "unknown"},
		{`"Workers":[]`, `"Workers":[{"Worker Number":0,"Actual Loops":0}]`, "unknown"},
	} {
		for _, kind := range []string{"Seq Scan", "Index Scan", "Index Only Scan"} {
			raw := strings.Replace(plan, tc.from, tc.to, 1)
			raw = strings.Replace(raw, "Seq Scan", kind, 1)
			got, err := InspectCoverage([]byte(raw), "1.1")
			if err != nil || got.Worker != tc.want || tc.want == "yes" && !strings.Contains(got.Reason, "Single Copy") {
				t.Errorf("%s to %s: %+v, %v", tc.from, tc.to, got, err)
			}
		}
	}
	// The same JSON can come from an invisible Gather or a serial plan.
	const hidden = `[{"Plan":{"Node Type":"Seq Scan","Parallel Aware":false,"Actual Loops":1,"Actual Rows":15}}]`
	if got, err := InspectCoverage([]byte(hidden), "1"); err != nil || got.Worker != "unknown" {
		t.Fatal(got, err)
	}
}

func TestWorkerCoverageDoesNotAttributeAggregateLoops(t *testing.T) {
	trace := gatherTrace("Gather", 1, 2, `"Actual Loops":2,"Workers":[]`)
	got, err := InspectCoverage(trace, "1.1")
	if err != nil || got.Executed != "yes" || got.Worker != "unknown" || got.Loops != "2" ||
		!strings.Contains(got.Reason, "aggregate loops") || !strings.Contains(got.Reason, "new observation") {
		t.Fatal(got, err)
	}
}

func TestWorkerCoverageDoesNotBorrowEvidence(t *testing.T) {
	data := []byte(`[{"Plan":{"Node Type":"Nested Loop","Plans":[
 {"Node Type":"Append","Actual Loops":1},
 {"Node Type":"Gather","Actual Loops":1,"Workers Launched":1,"Plans":[
 {"Node Type":"Seq Scan","Parent Relationship":"Outer","Actual Loops":1,"Workers":[{"Worker Number":0,"Actual Loops":1}]},
 {"Node Type":"Result","Parent Relationship":"InitPlan","Actual Loops":1}]}]}}]`)
	for _, path := range []string{"1", "1.1", "1.2", "1.2.2"} {
		got, err := InspectCoverage(data, path)
		if err != nil || got.Worker != "unknown" || got.GatherPath != "" {
			t.Errorf("%s: %+v %v", path, got, err)
		}
	}
	got, err := InspectCoverage(data, "1.2.1")
	if err != nil || got.Worker != "yes" || got.GatherPath != "1.2" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestWorkerCoverageRejectsBadEvidence(t *testing.T) {
	for _, extra := range []string{
		`"Actual Loops":0,"Actual Rows":0.01`,
		`"Actual Loops":1,"Workers":[{"Worker Number":0,"Actual Loops":0,"Actual Rows":3}]`,
		`"Actual Loops":null`, `"Actual Loops":-1`, `"Actual Loops":0.1`, `"Actual Loops":"1"`,
		`"Actual Loops":0,"Actual Loops":1`,
		`"Actual Loops":0,"Workers":[{"Worker Number":0,"Actual Loops":1}]`,
		`"Actual Loops":1,"Workers":[{"Worker Number":0},{"Worker Number":0}]`,
		`"Actual Loops":1,"Workers":[{"Worker Number":1,"Actual Loops":1}]`,
		`"Actual Loops":1,"Workers":[{"Actual Loops":1}]`,
	} {
		if _, err := InspectCoverage(gatherTrace("Gather", 1, 1, extra), "1.1"); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
	plan := gatherTrace("Gather", 1, 0, `"Actual Loops":1`)
	for _, path := range []string{"", "0", "2", "1.", "1.0", "1.01", "1.2", "1.1.1", "1.-1", "1.+1", strings.Repeat("1.", 130) + "1"} {
		if _, err := InspectCoverage(plan, path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
}

func TestWorkerCoverageNestedScope(t *testing.T) {
	plan := []byte(`[{"Plan":{"Node Type":"Gather","Actual Loops":1,"Workers Launched":1,"Plans":[
	  {"Node Type":"Append","Parent Relationship":"Outer","Plans":[
	   {"Node Type":"Gather Merge","Parent Relationship":"Member","Actual Loops":1,"Workers Launched":0,
	    "Plans":[{"Node Type":"Sort","Parent Relationship":"Outer","Actual Loops":1}]},
	   {"Node Type":"Result","Parent Relationship":"InitPlan","Actual Loops":1}]}]}}]`)
	got, err := InspectCoverage(plan, "1.1.1.1")
	if err != nil || got.Worker != "no" || got.GatherPath != "1.1.1" {
		t.Fatalf("nested: %+v %v", got, err)
	}
	got, err = InspectCoverage(plan, "1.1.2")
	if err != nil || got.Worker != "unknown" || got.GatherPath != "" {
		t.Fatalf("initplan: %+v %v", got, err)
	}
}

// EXPLAIN prints a shared SubPlan only once, not once per reference.
// The display parent alone cannot tell us every place it ran.
func TestWorkerCoverageSharedSubplan(t *testing.T) {
	for _, relation := range []string{"SubPlan", "InitPlan", "", "extension"} {
		child := fmt.Sprintf(`"Actual Loops":1,"Plans":[{"Node Type":"Result","Actual Loops":1,"Parent Relationship":%q}]`, relation)
		got, err := InspectCoverage(gatherTrace("Gather", 1, 0, child), "1.1.1")
		if err != nil || got.Worker != "unknown" || got.GatherPath != "" || got.Executed != "yes" {
			t.Errorf("%q: %+v %v", relation, got, err)
		}
	}
}

func TestWorkerCoverageIncompletePlan(t *testing.T) {
	for _, s := range []string{
		`[{"Plan":{"Node Type":"Index Scan","Plan Rows":1}}]`,
		`[{"Plan":{"Node Type":"Seq Scan","actual loops":0}}]`,
	} {
		got, err := InspectCoverage([]byte(s), "1")
		if err != nil || got.Worker != "unknown" || got.Executed != "unknown" {
			t.Errorf("%s: %+v %v", s, got, err)
		}
	}
	for _, s := range []string{`[]`, `[{},{}]`, `[{"Plan":null}]`, `[{"Plan":{"Node Type":"Result"}}]{}`} {
		if _, err := InspectCoverage([]byte(s), "1"); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

// A Parallel Append can dispatch one child to the leader alone. Without
// VERBOSE the same empty worker list could hide real worker activity.
func TestWorkerCoverageEmptyDetail(t *testing.T) {
	const verbose = `[{"Plan":{"Node Type":"Gather","Actual Loops":1,"Workers Launched":1,"Plans":[
 {"Node Type":"Append","Parent Relationship":"Outer","Actual Loops":2,
  "Workers":[{"Worker Number":0,"Actual Loops":1}],"Plans":[
  {"Node Type":"Seq Scan","Parent Relationship":"Member","Actual Loops":1,"Workers":[]}]}]}}]`
	for _, tc := range []struct{ from, to, want string }{
		{"", "", "no"},
		{`,"Workers":[]`, "", "unknown"},
		{`"Workers":[]`, `"Workers":[{"Worker Number":0}]`, "no"},
		{`"Workers":[]`, `"Workers":[{"Worker Number":0,"Actual Rows":0}]`, "unknown"},
		{`"Actual Loops":2`, `"Actual Loops":1`, "unknown"},
		{`"Workers":[]`, `"Workers":[{"Worker Number":0,"Actual Loops":1}]`, "yes"},
		{`"Member"`, `"SubPlan"`, "unknown"},
		{`"Member"`, `"InitPlan"`, "unknown"},
		{`"Actual Loops":1,"Workers Launched"`, `"Actual Loops":2,"Workers Launched"`, "unknown"},
		{`"Worker Number":0`, `"Worker Number":1`, "unknown"},
		{`{"Worker Number":0,"Actual Loops":1}`, "", "unknown"},
		{`"Seq Scan"`, `"Custom Scan"`, "unknown"},
	} {
		raw := strings.Replace(verbose, tc.from, tc.to, 1)
		got, err := InspectCoverage([]byte(raw), "1.1.1")
		if err != nil || got.Worker != tc.want || got.Executed != "yes" {
			t.Errorf("%s to %s: %+v, %v", tc.from, tc.to, got, err)
		}
	}
}

func TestWorkerCoverageSeparateBranch(t *testing.T) {
	const plan = `[{"Plan":{"Node Type":"Nested Loop","Actual Loops":1,"Plans":[
 {"Node Type":"Gather","Parent Relationship":"Outer","Actual Loops":1,"Workers Launched":1,"Plans":[
  {"Node Type":"Seq Scan","Parent Relationship":"Outer","Actual Loops":1,
   "Workers":[{"Worker Number":0,"Actual Loops":1}]}]},
 {"Node Type":"Append","Parent Relationship":"Inner","Actual Loops":4,"Plans":[
  {"Node Type":"Index Scan","Parent Relationship":"Member","Actual Loops":3}]}]}}]`
	for _, tc := range []struct{ from, to, want string }{
		{"", "", "no"},
		{`"Inner"`, `"SubPlan"`, "unknown"},
		{`"Member"`, `"extension"`, "unknown"},
		{`"Gather"`, `"Gather Merge"`, "no"},
		{`"Worker Number":0`, `"Worker Number":2`, "unknown"},
		{`"Workers Launched":1`, `"Workers Launched":0`, "unknown"},
		{`{"Worker Number":0,"Actual Loops":1}`, "", "unknown"},
		{`"Index Scan"`, `"Foreign Scan"`, "unknown"},
	} {
		raw := strings.Replace(plan, tc.from, tc.to, 1)
		got, err := InspectCoverage([]byte(raw), "1.2.1")
		if err != nil || got.Worker != tc.want || got.GatherPath != "" || got.Executed != "yes" {
			t.Errorf("%s to %s: %+v, %v", tc.from, tc.to, got, err)
		}
	}
}
