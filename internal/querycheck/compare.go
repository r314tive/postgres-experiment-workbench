package querycheck

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Comparison is derived from the verified observations on every read. No
// narrative, cached delta, or inference is accepted from a transported run.
type Comparison struct {
	FromKB     int       `json:"from_work_mem_kb"`
	ToKB       int       `json:"to_work_mem_kb"`
	SameResult bool      `json:"same_result"`
	Findings   []Finding `json:"findings"`
	Omitted    int       `json:"omitted,omitempty"`
}

type Finding struct {
	Kind string `json:"kind"`
	Node string `json:"node"`
	Text string `json:"text"`
}

// Compare returns nil for a single observation or a probe that could not run.
func Compare(r Result) (*Comparison, error) {
	report, err := prepareReport(r)
	return report.Comparison, err
}

func (c *Comparison) add(kind, path, format string, args ...any) {
	if len(c.Findings) >= 12 {
		c.Omitted++
		// Prefer a change of access path or storage over another row count.
		if kind == "rows" || kind == "loops" {
			return
		}
		i := len(c.Findings) - 1
		for i >= 0 && c.Findings[i].Kind != "rows" && c.Findings[i].Kind != "loops" {
			i--
		}
		if i < 0 {
			return
		}
		c.Findings = slices.Delete(c.Findings, i, i+1)
	}
	text := fmt.Sprintf(format, args...)
	// Names and sort keys may contain control characters, even in a valid plan.
	text = strings.TrimSuffix(strings.TrimPrefix(strconv.Quote(text), `"`), `"`)
	c.Findings = append(c.Findings, Finding{Kind: kind, Node: path, Text: text})
}

func comparePlans(r Result, a, b planNode) *Comparison {
	left, right := r.Observations[0], r.Observations[1]
	c := &Comparison{FromKB: left.WorkMemKB, ToKB: right.WorkMemKB, SameResult: left.Value == right.Value}
	if !c.SameResult {
		c.add("result", "1", "The returned values differ. Do not compare these executions as equivalent work.")
	}
	// Only root counters are totals. The same I/O may be visible on multiple
	// ancestors of a sort, hash or scan.
	if a.TempRead != b.TempRead || a.TempWrite != b.TempWrite {
		c.add("temp", "1", "Temporary blocks read: %s → %s; written: %s → %s.", a.TempRead, b.TempRead, a.TempWrite, b.TempWrite)
	}
	if a.Read != b.Read || a.Hit != b.Hit {
		c.add("buffers", "1", "Shared blocks hit: %s → %s; read: %s → %s. Reads may be served by the OS cache.", a.Hit, b.Hit, a.Read, b.Read)
	}
	if a.WAL != b.WAL {
		c.add("wal", "1", "WAL generated: %s → %s bytes.", a.WAL, b.WAL)
	}
	c.walk("1", a, b)
	if len(c.Findings) == 0 {
		c.add("unchanged", "1", "No change detected in the compared operators, row counts, storage methods or root counters.")
	}
	return c
}

// Match paths only under equivalent operators with the same child roles.
// A replaced subtree or reordered join must not look like a matched scan.
func (c *Comparison) walk(path string, a, b planNode) {
	if a.Kind != b.Kind || a.Index != b.Index || a.Relation != b.Relation || a.Alias != b.Alias ||
		a.Role != b.Role || a.Strategy != b.Strategy || a.Join != b.Join {
		before, after := a.name(), b.name()
		if a.Role != b.Role {
			before = a.Role + " " + before
			after = b.Role + " " + after
		}
		c.add("operator", path, "Plan position changed: %s → %s. Descendants are not paired.", before, after)
		c.unpairedStorage(path, a, c.FromKB)
		c.unpairedStorage(path, b, c.ToKB)
		return
	}
	if !slices.Equal(a.SortKeys, b.SortKeys) {
		c.add("sort_key", path, "Sort keys changed: %s → %s. Descendants are not paired.", strings.Join(a.SortKeys, ", "), strings.Join(b.SortKeys, ", "))
		c.unpairedStorage(path, a, c.FromKB)
		c.unpairedStorage(path, b, c.ToKB)
		return
	}
	if a.Loops != b.Loops {
		c.add("loops", path, "%s execution loops: %s → %s.", a.name(), a.Loops, b.Loops)
	}
	if a.Loops != "0" && b.Loops != "0" {
		if a.Sort != b.Sort || a.SpaceType != b.SpaceType || a.SpaceUsed != b.SpaceUsed {
			c.add("sort", path, "Sort: %s → %s.", a.sortDescription(), b.sortDescription())
		}
		for _, pair := range [][3]string{
			{"Hash batches", a.Batches.String(), b.Batches.String()},
			{"HashAggregate batches", a.AggBatches.String(), b.AggBatches.String()},
			{"Disk usage (kB)", a.DiskUsage.String(), b.DiskUsage.String()},
			{"Peak memory (kB)", a.PeakMemory.String(), b.PeakMemory.String()},
		} {
			if pair[1] != pair[2] {
				c.add("storage", path, "%s: %s → %s.", pair[0], observed(pair[1]), observed(pair[2]))
			}
		}
		if a.Estimated != b.Estimated || normalizedRows(a.Actual.String()) != normalizedRows(b.Actual.String()) {
			c.add("rows", path, "%s rows per loop: estimated %s → %s; actual %s → %s.", a.name(), a.Estimated, b.Estimated, a.Actual, b.Actual)
		}
	}
	if len(a.Children) != len(b.Children) {
		c.add("branches", path, "%s inputs: %d → %d. Descendants are not paired.", a.name(), len(a.Children), len(b.Children))
		c.childStorage(path, a, c.FromKB)
		c.childStorage(path, b, c.ToKB)
		return
	}
	for i := range a.Children {
		c.walk(path+"."+strconv.Itoa(i+1), a.Children[i], b.Children[i])
	}
}

// validatePlan accepts plain non-negative decimals. Do not lose fractional
// per-loop counts or turn a change in display precision into a finding.
func normalizedRows(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

// A change of strategy can replace an entire sort or hash subtree. Report
// local observations at each setting, not a delta between unrelated nodes.
func (c *Comparison) unpairedStorage(path string, n planNode, kb int) {
	if n.Loops != "0" {
		if n.SpaceType == "Disk" {
			c.add("storage", path, "At %d kB, %s used %s.", kb, n.name(), n.sortDescription())
		}
		if n.DiskUsage != "" && n.DiskUsage != "0" {
			detail := ""
			if n.AggBatches != "" {
				detail = fmt.Sprintf(" (%s hash batches)", n.AggBatches)
			}
			c.add("storage", path, "At %d kB, %s used %s kB on disk%s.", kb, n.name(), n.DiskUsage, detail)
		}
		if n.Batches != "" && n.Batches != "0" && n.Batches != "1" {
			c.add("storage", path, "At %d kB, %s used %s batches.", kb, n.name(), n.Batches)
		}
	}
	c.childStorage(path, n, kb)
}

func (c *Comparison) childStorage(path string, n planNode, kb int) {
	for i, child := range n.Children {
		c.unpairedStorage(path+"."+strconv.Itoa(i+1), child, kb)
	}
}

func observed(s string) string {
	if s == "" {
		return "not reported"
	}
	return s
}

func (n planNode) sortDescription() string {
	if n.SpaceType == "" {
		return observed(n.Sort)
	}
	return fmt.Sprintf("%s (%s, %s kB)", observed(n.Sort), strings.ToLower(n.SpaceType), n.SpaceUsed)
}
