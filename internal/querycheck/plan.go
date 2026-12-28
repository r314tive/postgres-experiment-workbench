package querycheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// PostgreSQL 18 can report fractional per-loop row counts. Block counts,
// sizes and loop counts must still be non-negative integers.
var decimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func validNumber(raw any, fractional bool) bool {
	n, ok := raw.(json.Number)
	return ok && len(n) <= 48 && decimal.MatchString(n.String()) && (fractional || !strings.Contains(n.String(), "."))
}

// Inspect the raw EXPLAIN tree, not the derived presentation. PostgreSQL may
// add other fields across majors; these counters are requested by the probe.
func decodePlan(plan json.RawMessage) (map[string]any, error) {
	var entries []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(plan))
	decoder.UseNumber()
	if err := decoder.Decode(&entries); err != nil || len(entries) != 1 || !json.Valid(plan) {
		return nil, fmt.Errorf("expected a single EXPLAIN plan")
	}
	return entries[0], nil
}

func validatePlan(plan json.RawMessage, workMemKB int) error {
	entry, err := decodePlan(plan)
	if err != nil {
		return err
	}
	if !validNumber(entry["Execution Time"], true) {
		return fmt.Errorf("missing execution time")
	}
	// SETTINGS omits default values. When PostgreSQL records work_mem, it
	// must refer to this variant, including after offline transport.
	if raw, found := entry["Settings"]; found {
		settings, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("invalid plan settings")
		}
		if recorded, found := settings["work_mem"]; found {
			mem, ok := recorded.(string)
			if !ok || (mem != fmt.Sprintf("%dkB", workMemKB) && (workMemKB%1024 != 0 || mem != fmt.Sprintf("%dMB", workMemKB/1024))) {
				return fmt.Errorf("plan work_mem does not match observation")
			}
		}
	}
	return validateNode(entry["Plan"], 0)
}

func validateNode(raw any, depth int) error {
	node, ok := raw.(map[string]any)
	if !ok || depth > 128 {
		return fmt.Errorf("invalid plan node")
	}
	if kind, ok := node["Node Type"].(string); !ok || kind == "" {
		return fmt.Errorf("missing node type")
	}
	for _, key := range []string{"Plan Rows", "Actual Rows", "Actual Loops", "Shared Hit Blocks", "Shared Read Blocks", "Temp Read Blocks", "Temp Written Blocks", "WAL Bytes"} {
		if !validNumber(node[key], key == "Actual Rows") {
			return fmt.Errorf("invalid %s", key)
		}
		if depth == 0 && (key == "Actual Rows" || key == "Actual Loops") {
			whole, fraction, _ := strings.Cut(node[key].(json.Number).String(), ".")
			if whole != "1" || strings.Trim(fraction, "0") != "" {
				return fmt.Errorf("expected one result row in one execution")
			}
		}
	}
	for _, key := range []string{"Hash Batches", "HashAgg Batches", "Sort Space Used", "Peak Memory Usage", "Disk Usage"} {
		if val, found := node[key]; found && !validNumber(val, false) {
			return fmt.Errorf("invalid %s", key)
		}
	}
	for _, key := range []string{"Relation Name", "Index Name", "Alias", "Parent Relationship", "Join Type", "Strategy", "Sort Method"} {
		if raw, found := node[key]; found {
			if _, ok := raw.(string); !ok {
				return fmt.Errorf("invalid %s", key)
			}
		}
	}
	if keys, found := node["Sort Key"]; found {
		list, ok := keys.([]any)
		if !ok {
			return fmt.Errorf("invalid Sort Key")
		}
		for _, v := range list {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("invalid Sort Key entry")
			}
		}
	}
	space, hasType := node["Sort Space Type"]
	_, hasSize := node["Sort Space Used"]
	if hasSize != hasType || hasType && space != "Disk" && space != "Memory" {
		return fmt.Errorf("invalid sort space evidence")
	}
	if children, found := node["Plans"]; found {
		plans, ok := children.([]any)
		if !ok || len(plans) == 0 {
			return fmt.Errorf("invalid child plans")
		}
		for _, child := range plans {
			if err := validateNode(child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
