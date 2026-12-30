package querycheck

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

// Coverage concerns one position in one supplied plan. It does not certify
// the plan's origin or connect the node to a separate scalar execution.
type Coverage struct {
	Digest      string          `json:"sha256"`
	Path        string          `json:"path"`
	Node        string          `json:"node"`
	Relation    string          `json:"relation,omitempty"`
	Loops       string          `json:"loops,omitempty"`
	GatherPath  string          `json:"gather_path,omitempty"`
	GatherLoops string          `json:"gather_loops,omitempty"`
	Planned     string          `json:"planned,omitempty"`
	Launched    string          `json:"launched,omitempty"`
	Executed    string          `json:"executed"`
	Worker      string          `json:"worker"`
	Reason      string          `json:"reason"`
	Alias       string          `json:"alias,omitempty"`
	Conditions  []PlanCondition `json:"conditions,omitempty"`
}

type PlanCondition struct {
	Field      string `json:"field"`
	Expression string `json:"expression"`
}

func ReadCoverage(file, path string, showConditions bool) (Coverage, error) {
	data, err := strictjson.ReadFile(file, maxResult)
	if err != nil {
		return Coverage{}, err
	}
	return inspectCoverage(data, path, showConditions)
}

// Keep missing counters distinct from explicit zero and do not accept
// strings, fractional counts or a rounded floating-point approximation.
func counter(n map[string]any, key string) (string, error) {
	raw, ok := n[key]
	if !ok {
		return "", nil
	}
	if !validNumber(raw, false) {
		return "", fmt.Errorf("invalid %s", key)
	}
	v := raw.(json.Number).String()
	if _, err := strconv.ParseUint(v, 10, 63); err != nil {
		return "", fmt.Errorf("invalid %s", key)
	}
	return v, nil
}

func InspectCoverage(data []byte, path string) (Coverage, error) {
	return inspectCoverage(data, path, false)
}

func inspectCoverage(data []byte, path string, showConditions bool) (Coverage, error) {
	if len(data) > maxResult || len(path) > 2048 || strings.Count(path, ".") > 128 {
		return Coverage{}, fmt.Errorf("plan or node path too large")
	}
	// Check duplicate keys before decoding into maps with exact field names.
	var raw json.RawMessage
	if err := strictjson.ParseAllowNull(data, &raw); err != nil {
		return Coverage{}, err
	}
	entry, err := decodePlan(raw)
	if err != nil {
		return Coverage{}, err
	}
	parts := strings.Split(path, ".")
	if parts[0] != "1" {
		return Coverage{}, fmt.Errorf("node path must start at 1")
	}
	node, _ := entry["Plan"].(map[string]any)
	branch := []map[string]any{node}
	c := Coverage{
		Digest: fmt.Sprintf("%x", sha256.Sum256(data)), Path: path,
		Executed: "unknown", Worker: "unknown",
	}
	for i, part := range parts {
		if i > 0 {
			children, _ := node["Plans"].([]any)
			index, err := strconv.Atoi(part)
			if err != nil || index < 1 || index > len(children) || strconv.Itoa(index) != part {
				return Coverage{}, fmt.Errorf("no plan node at %q", path)
			}
			child, _ := children[index-1].(map[string]any)
			if child == nil {
				return Coverage{}, fmt.Errorf("invalid child node")
			}
			// EXPLAIN shows a shared SubPlan only once, even if several
			// parents reference it. Don't inherit a launch count through
			// that display edge, an InitPlan or an unknown relationship.
			role, _ := child["Parent Relationship"].(string)
			gather := c.Node == "Gather" || c.Node == "Gather Merge"
			ordinary := role == "Outer" || role == "Inner" || role == "Member" || role == "Subquery"
			if gather || !ordinary {
				c.GatherPath, c.GatherLoops, c.Planned, c.Launched = "", "", "", ""
				if gather && role == "Outer" {
					c.GatherPath = strings.Join(parts[:i], ".")
					if err := c.gather(node); err != nil {
						return Coverage{}, err
					}
				}
			}
			node = child
			branch = append(branch, node)
		}
		c.Node, _ = node["Node Type"].(string)
		if strings.TrimSpace(c.Node) == "" {
			return Coverage{}, fmt.Errorf("missing node type at %s", strings.Join(parts[:i+1], "."))
		}
	}
	if c.Node == "Gather" || c.Node == "Gather Merge" {
		// Its launches describe the child, not execution of this node.
		// Validate them without replacing the enclosing scope.
		own := Coverage{GatherPath: path}
		if err := own.gather(node); err != nil {
			return Coverage{}, err
		}
	}
	if name, present := node["Relation Name"]; present {
		var ok bool
		if c.Relation, ok = name.(string); !ok {
			return Coverage{}, fmt.Errorf("invalid Relation Name at %s", path)
		}
	}
	c.Loops, err = observedLoops(node)
	if err != nil {
		return Coverage{}, err
	}
	if err := c.decide(node); err != nil {
		return Coverage{}, err
	}
	if c.Worker == "unknown" && c.Executed == "yes" {
		c.checkScanBranch(branch)
	}
	// Conditions may include literal values. Never carry them into the
	// default report, or infer execution from the text of a predicate.
	if showConditions {
		c.Alias, _ = node["Alias"].(string)
		for _, field := range []string{"Index Cond", "Recheck Cond", "Hash Cond", "Merge Cond", "Join Filter", "Filter", "One-Time Filter", "TID Cond"} {
			raw, ok := node[field]
			if !ok {
				continue
			}
			expr, ok := raw.(string)
			if !ok || strings.TrimSpace(expr) == "" {
				return Coverage{}, fmt.Errorf("invalid %s at %s", field, path)
			}
			c.Conditions = append(c.Conditions, PlanCondition{Field: field, Expression: expr})
		}
	}
	return c, nil
}

// Structural answers require an ordinary path from the root. A shared
// SubPlan can run below a different Gather than its display parent.
func (c *Coverage) checkScanBranch(branch []map[string]any) {
	switch c.Node {
	case "Seq Scan", "Index Scan", "Index Only Scan", "Bitmap Heap Scan",
		"Bitmap Index Scan", "Tid Scan", "Tid Range Scan", "Sample Scan":
	default:
		return
	}
	var gathers int
	for i, n := range branch {
		if i == 0 {
			continue
		}
		switch n["Parent Relationship"] {
		case "Outer", "Inner", "Member", "Subquery":
		default:
			return
		}
		parent := branch[i-1]
		switch parent["Node Type"] {
		case "Gather", "Gather Merge":
			gathers++
			if n["Parent Relationship"] != "Outer" || gathers > 1 {
				return
			}
		case "Custom Scan", "Foreign Scan":
			return
		}
	}
	scan := branch[len(branch)-1]
	if gathers == 1 {
		workers, ok := scan["Workers"].([]any)
		if !ok || c.GatherLoops != "1" || c.Launched == "" || c.Launched == "0" {
			return
		}
		// In ExecGather, Single Copy disables the local scan if a worker
		// launched. A non-verbose plan can still print an empty list.
		directScan := c.Node == "Seq Scan" || c.Node == "Index Scan" || c.Node == "Index Only Scan"
		if directScan && len(branch) == 2 && branch[0]["Node Type"] == "Gather" && branch[0]["Single Copy"] == true &&
			c.Planned == "1" && c.Launched == "1" && scan["Parallel Aware"] == false &&
			c.Loops == "1" && len(workers) == 0 {
			c.Worker = "yes"
			c.Reason = "Inferred from Single Copy: Gather launched one worker, so the leader did not run its input scan. The scan ran once."
			return
		}
		// PG can open an IO group for an unused slot. Accept only the
		// number alone; partial row or timing data isn't an empty slot.
		for _, raw := range workers {
			w, _ := raw.(map[string]any)
			if len(w) != 1 || w["Worker Number"] == nil {
				return
			}
		}
		// ExplainFlushWorkersState can print [] even without VERBOSE.
		// The parent's positive worker loops establish that the same
		// EXPLAIN included per-worker loop counts, not who ran the scan.
		if worker, leader := participants(branch[len(branch)-2], *c); worker && leader {
			c.Worker = "no"
			c.Reason = "The parent reports both leader and worker loops. The scan lists no worker activity."
		}
		return
	}
	if _, ok := scan["Workers"]; ok {
		return
	}
	for i := 1; i < len(branch); i++ {
		if hasParallelSibling(branch[i-1]) {
			c.Worker = "no"
			c.Reason = "Worker loops are visible in a separate Gather branch. This scan is outside that branch and has no enclosing Gather."
			return
		}
	}
}

func participants(n map[string]any, scope Coverage) (worker, leader bool) {
	loops, err := observedLoops(n)
	if err != nil || loops == "" || loops == "0" {
		return false, false
	}
	scope.Loops = loops
	detail, err := scope.workerLoops(n)
	if err != nil || detail.witness == "" {
		return false, false
	}
	count, _ := strconv.ParseUint(loops, 10, 63)
	return true, count > detail.total
}

// Worker detail in another visible branch also rules out an invisible
// top-level Gather: PostgreSQL hides all worker detail in that case.
func hasParallelSibling(parent map[string]any) bool {
	siblings, _ := parent["Plans"].([]any)
	for _, raw := range siblings {
		n, _ := raw.(map[string]any)
		if n["Node Type"] != "Gather" && n["Node Type"] != "Gather Merge" {
			continue
		}
		switch n["Parent Relationship"] {
		case "Outer", "Inner", "Member":
		default:
			continue
		}
		var scope Coverage
		if scope.gather(n) != nil || scope.GatherLoops != "1" || scope.Launched == "" || scope.Launched == "0" {
			continue
		}
		children, _ := n["Plans"].([]any)
		for _, raw := range children {
			child, _ := raw.(map[string]any)
			if worker, _ := participants(child, scope); child["Parent Relationship"] == "Outer" && worker {
				return true
			}
		}
	}
	return false
}

// PostgreSQL prints zero rows for a node that never ran. The reverse
// inference is invalid: a filter can discard every row of an executed scan.
func observedLoops(node map[string]any) (string, error) {
	loops, err := counter(node, "Actual Loops")
	if err != nil {
		return "", err
	}
	if rows, present := node["Actual Rows"]; present {
		if !validNumber(rows, true) {
			return "", fmt.Errorf("invalid Actual Rows")
		}
		if loops == "0" && normalizedRows(rows.(json.Number).String()) != "0" {
			return "", fmt.Errorf("nonzero rows with zero loops")
		}
	}
	return loops, nil
}

func (c *Coverage) gather(node map[string]any) error {
	var err error
	if c.GatherLoops, err = observedLoops(node); err != nil {
		return err
	}
	if c.Planned, err = counter(node, "Workers Planned"); err != nil {
		return err
	}
	if c.Launched, err = counter(node, "Workers Launched"); err != nil {
		return err
	}
	if c.Launched != "" {
		launched, _ := strconv.ParseUint(c.Launched, 10, 63)
		planned, _ := strconv.ParseUint(c.Planned, 10, 63)
		if (c.Planned != "" && launched > planned) || (c.GatherLoops == "0" && launched != 0) {
			return fmt.Errorf("inconsistent launch count at %s", c.GatherPath)
		}
	}
	return nil
}

// Only positive nloops are execution evidence. With IO enabled a worker
// slot can be printed even when all it contains is a Worker Number.
type workerDetail struct {
	witness string
	total   uint64
}

func (c Coverage) workerLoops(node map[string]any) (workerDetail, error) {
	var workers []any
	if raw, ok := node["Workers"]; ok {
		workers, ok = raw.([]any)
		if !ok {
			return workerDetail{}, fmt.Errorf("invalid Workers")
		}
	}
	seen := make(map[string]bool)
	var witness string
	var total uint64
	for _, raw := range workers {
		w, _ := raw.(map[string]any)
		id, err := counter(w, "Worker Number")
		if err != nil || id == "" || seen[id] {
			return workerDetail{}, fmt.Errorf("missing, invalid or duplicate Worker Number")
		}
		seen[id] = true
		loops, err := observedLoops(w)
		if err != nil {
			return workerDetail{}, err
		}
		active := loops != "" && loops != "0"
		// An unused slot can exist outside the set actually launched.
		// Launch counts are from the current Gather state, not a history
		// across rescans. Only use them as a bound for one execution.
		bound := c.Planned
		if active && c.GatherLoops == "1" && c.Launched != "" {
			bound = c.Launched
		}
		if bound != "" {
			limit, _ := strconv.ParseUint(bound, 10, 63)
			n, _ := strconv.ParseUint(id, 10, 63)
			if n >= limit {
				return workerDetail{}, fmt.Errorf("worker %s outside Gather range", id)
			}
		}
		if !active {
			continue
		}
		count, _ := strconv.ParseUint(loops, 10, 63)
		if c.Loops != "" {
			limit, _ := strconv.ParseUint(c.Loops, 10, 63)
			if count > limit-total {
				return workerDetail{}, fmt.Errorf("worker loops exceed node loops")
			}
			total += count
		}
		if witness == "" {
			witness = fmt.Sprintf("Worker %s at this node: Actual Loops = %s.", id, loops)
		}
	}
	return workerDetail{witness: witness, total: total}, nil
}

func (c *Coverage) decide(node map[string]any) error {
	switch c.Loops {
	case "":
	case "0":
		c.Executed = "no"
	default:
		c.Executed = "yes"
	}
	detail, err := c.workerLoops(node)
	if err != nil {
		return err
	}
	witness := detail.witness
	switch {
	case c.GatherLoops == "0" && (witness != "" || c.Executed == "yes"):
		return fmt.Errorf("node activity below unexecuted Gather")
	case c.Executed == "no":
		c.Worker = "no"
		c.Reason = "The node recorded zero loops. This does not explain why."
	case witness != "":
		c.Executed, c.Worker = "yes", "yes"
		c.Reason = witness
	case c.GatherLoops == "1" && c.Launched == "0":
		c.Worker = "no"
		c.Reason = "The enclosing Gather ran once and launched no workers."
	case c.GatherPath == "":
		c.Reason = "No enclosing Gather identified for this branch. Check the unabridged plan."
	case c.GatherLoops != "" && c.GatherLoops != "1" && c.GatherLoops != "0":
		c.Reason = "A launch count cannot describe every rescan. Check per-worker loops."
	default:
		c.Reason = "No positive per-worker loops recorded here. This report does not infer participation from aggregate loops. For a new observation, use EXPLAIN (ANALYZE, VERBOSE, FORMAT JSON)."
	}
	return nil
}
