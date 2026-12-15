package querycheck

import (
	"encoding/json"
	"fmt"
)

// Inspect the raw EXPLAIN tree, not the derived presentation. PostgreSQL may
// add other fields across majors; these counters are requested by the probe.
func validatePlan(plan json.RawMessage, workMemKB int) error {
	var entries []map[string]any
	if err := json.Unmarshal(plan, &entries); err != nil || len(entries) != 1 {
		return fmt.Errorf("expected a single EXPLAIN plan")
	}
	if n, ok := entries[0]["Execution Time"].(float64); !ok || n < 0 {
		return fmt.Errorf("missing execution time")
	}
	// SETTINGS omits default values. When PostgreSQL records work_mem, it
	// must refer to this variant, including after offline transport.
	if raw, found := entries[0]["Settings"]; found {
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
	return validateNode(entries[0]["Plan"], 0)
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
		n, ok := node[key].(float64)
		if !ok || n < 0 {
			return fmt.Errorf("invalid %s", key)
		}
		if depth == 0 && (key == "Actual Rows" || key == "Actual Loops") && n != 1 {
			return fmt.Errorf("expected one result row in one execution")
		}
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
