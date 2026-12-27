package experimentplan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/datasetplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
	"github.com/r314tive/postgres-experiment-workbench/internal/topologyinspect"
	"github.com/r314tive/postgres-experiment-workbench/internal/workloadplan"
)

type Plan struct {
	Spec     speccatalog.Spec
	Fields   map[string]string
	Phases   []Phase
	Previews []Preview
}

type Phase struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Details string `json:"details"`
}

type Preview struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type PreviewOptions struct {
	Expanded  bool
	LookupEnv func(string) (string, bool)
}

func Build(catalog speccatalog.Catalog, input string) (Plan, error) {
	return BuildPreview("", catalog, input, PreviewOptions{})
}

func BuildExpanded(root string, catalog speccatalog.Catalog, input string) (Plan, error) {
	return BuildPreview(root, catalog, input, PreviewOptions{Expanded: true})
}

// BuildPreview projects only the selected run settings into a static plan.
// Internal consumers of Build and BuildPrepared never read the process environment.
func BuildPreview(root string, catalog speccatalog.Catalog, input string, options PreviewOptions) (Plan, error) {
	spec, err := catalog.Show("experiment", input)
	if err != nil {
		return Plan{}, err
	}
	if errs := catalog.Validate("experiment", []string{spec.ID}); len(errs) > 0 {
		return Plan{}, errors.Join(errs...)
	}
	plan, err := buildPrepared(spec, options.LookupEnv)
	if err != nil || !options.Expanded {
		return plan, err
	}
	return expand(root, catalog, plan)
}

// BuildPrepared builds a plan from a spec that was resolved and validated by
// an internal producer. It deliberately bypasses Catalog.Resolve: generated
// utility adapters live outside experiments/ and must not become generally
// addressable experiment inputs.
func BuildPrepared(spec speccatalog.Spec) (Plan, error) {
	if spec.Kind != "experiment" {
		return Plan{}, fmt.Errorf("prepared spec kind must be experiment: %s", spec.Kind)
	}
	if strings.TrimSpace(spec.ID) == "" || strings.TrimSpace(spec.Path) == "" || spec.Values == nil {
		return Plan{}, fmt.Errorf("prepared experiment spec is incomplete")
	}
	return buildPrepared(spec, nil)
}

func buildPrepared(spec speccatalog.Spec, lookup func(string) (string, bool)) (Plan, error) {
	values := spec.Values
	fields := map[string]string{
		"name":              defaultValue(values["EXPERIMENT_NAME"], spec.ID),
		"topology":          defaultValue(values["EXPERIMENT_TOPOLOGY"], "single"),
		"pg_config":         defaultValue(values["EXPERIMENT_PG_CONFIG"], "default"),
		"profile":           shellDefault(values["EXPERIMENT_PROFILE"]),
		"profile_size":      defaultValue(values["EXPERIMENT_PROFILE_SIZE"], "small"),
		"profile_seconds":   defaultValue(values["EXPERIMENT_PROFILE_SECONDS"], "30"),
		"dataset":           shellDefault(values["EXPERIMENT_DATASET_SPEC"]),
		"dataset_size":      defaultValue(values["EXPERIMENT_DATASET_SIZE"], "small"),
		"workload":          shellDefault(values["EXPERIMENT_WORKLOAD_SPEC"]),
		"backgrounds":       shellDefault(values["EXPERIMENT_BACKGROUND_SPECS"]),
		"background_warmup": defaultValue(values["EXPERIMENT_BACKGROUND_WARMUP"], "0"),
		"background_wait":   defaultValue(values["EXPERIMENT_BACKGROUND_WAIT"], "0"),
		"metrics":           defaultValue(values["EXPERIMENT_METRICS"], "1"),
		"metrics_interval":  defaultValue(values["EXPERIMENT_METRICS_INTERVAL"], "1"),
		"metrics_duration":  defaultValue(values["EXPERIMENT_METRICS_DURATION"], "30"),
		"metrics_samples":   shellDefault(values["EXPERIMENT_METRICS_SAMPLES"]),
		"snapshot":          defaultValue(values["EXPERIMENT_SNAPSHOT"], "1"),
		"runtime_reset":     defaultValue(values["EXPERIMENT_RUNTIME_RESET"], defaultValue(values["EXPERIMENT_DOCKER_RESET"], "0")),
		"state_writer":      defaultValue(values["EXPERIMENT_STATE_WRITER"], "go"),
		"scan_paths":        shellDefault(values["EXPERIMENT_SCAN_PATHS"]),
		"run_id":            shellDefault(values["EXPERIMENT_RUN_ID"]),
		"timeout":           shellDefault(values["EXPERIMENT_TIMEOUT"]),
	}
	if lookup != nil {
		runtime, _ := lookup("PGWORKBENCH_RUNTIME")
		runtime = strings.TrimSpace(runtime)
		switch runtime {
		case "", "docker":
		case "native":
			if fields["topology"] != "single" {
				return Plan{}, fmt.Errorf("native runtime supports topology single; experiment %s requests %s", spec.ID, fields["topology"])
			}
		default:
			return Plan{}, fmt.Errorf("unsupported runtime %q: expected docker or native", runtime)
		}
		if runtime != "" {
			fields["runtime"] = runtime
		}
		// run_experiment.sh restores exported overrides after sourcing the
		// spec. An explicitly empty switch falls back to 1, just like Bash.
		for _, key := range []string{"metrics", "snapshot"} {
			if value, ok := lookup("EXPERIMENT_" + strings.ToUpper(key)); ok {
				fields[key] = valueOr(value, "1")
			}
		}
		if id, _ := lookup("EXPERIMENT_RUN_ID"); strings.TrimSpace(id) != "" {
			fields["run_id"] = strings.TrimSpace(id)
		}
		if timeout, _ := lookup("PGWORKBENCH_EXECUTION_TIMEOUT"); strings.TrimSpace(timeout) != "" {
			fields["timeout"] = strings.TrimSpace(timeout)
		}
	}

	phases := []Phase{
		{Name: "runtime", Enabled: true, Details: fmt.Sprintf("start topology `%s` with PostgreSQL config `%s`; runtime reset `%s`", fields["topology"], fields["pg_config"], fields["runtime_reset"])},
		{Name: "dataset", Enabled: fields["dataset"] != "", Details: detailOr(fields["dataset"], "no dataset spec")},
		{Name: "profile setup", Enabled: fields["profile"] != "" && defaultValue(values["EXPERIMENT_PROFILE_SETUP"], "1") == "1", Details: profileSetupDetails(fields)},
		{Name: "profile run", Enabled: fields["profile"] != "" && defaultValue(values["EXPERIMENT_PROFILE_RUN"], "0") == "1", Details: profileRunDetails(fields, values)},
		{Name: "before hooks", Enabled: hasAny(values, "EXPERIMENT_BEFORE_SQL_FILES", "EXPERIMENT_BEFORE_SQL", "EXPERIMENT_BEFORE_SHELL"), Details: hookDetails(values, "EXPERIMENT_BEFORE_SQL_FILES", "EXPERIMENT_BEFORE_SQL", "EXPERIMENT_BEFORE_SHELL")},
		{Name: "snapshot before", Enabled: fields["snapshot"] == "1", Details: "capture PostgreSQL snapshot before workload"},
		{Name: "metrics", Enabled: fields["metrics"] == "1", Details: metricsDetails(fields)},
		{Name: "background workloads", Enabled: fields["backgrounds"] != "", Details: backgroundDetails(fields)},
		{Name: "foreground workload", Enabled: fields["workload"] != "", Details: detailOr(fields["workload"], "no foreground workload")},
		{Name: "background wait", Enabled: fields["background_wait"] == "1", Details: "wait for background workload processes before after-hooks"},
		{Name: "after hooks", Enabled: hasAny(values, "EXPERIMENT_AFTER_SQL_FILES", "EXPERIMENT_AFTER_SQL", "EXPERIMENT_AFTER_SHELL"), Details: hookDetails(values, "EXPERIMENT_AFTER_SQL_FILES", "EXPERIMENT_AFTER_SQL", "EXPERIMENT_AFTER_SHELL")},
		{Name: "snapshot after", Enabled: fields["snapshot"] == "1", Details: "capture PostgreSQL snapshot after workload"},
		{Name: "assertions", Enabled: hasAny(values, "EXPERIMENT_ASSERT_SQL_FILES", "EXPERIMENT_ASSERT_SQL", "EXPERIMENT_ASSERT_TRUE_SQL", "EXPERIMENT_ASSERT_SHELL"), Details: hookDetails(values, "EXPERIMENT_ASSERT_SQL_FILES", "EXPERIMENT_ASSERT_SQL", "EXPERIMENT_ASSERT_TRUE_SQL", "EXPERIMENT_ASSERT_SHELL")},
		{Name: "failure scan", Enabled: true, Details: scanDetails(fields)},
		{Name: "verdict", Enabled: true, Details: fmt.Sprintf("write `verdict.env` and `verdict.json` using state writer `%s`", fields["state_writer"])},
	}

	return Plan{Spec: spec, Fields: fields, Phases: phases}, nil
}

func expand(root string, catalog speccatalog.Catalog, plan Plan) (Plan, error) {
	topologyID := plan.Fields["topology"]
	if topologyID != "" && !isDynamic(topologyID) {
		var out bytes.Buffer
		if plan.Fields["runtime"] == "native" {
			// Mirror native_runtime.sh show without sourcing the pack or
			// looking up PostgreSQL binaries during a dry run.
			fmt.Fprintf(&out, "TOPOLOGY_NAME=%s\nTOPOLOGY_RUNTIME=native\nNATIVE_DATA_DIR=%s\n",
				topologyID, filepath.Join(root, ".tmp", "native", topologyID, "data"))
		} else {
			inspection, err := topologyinspect.Inspect(root, topologyID, topologyinspect.Options{})
			if err != nil {
				return Plan{}, err
			}
			if err := topologyinspect.Render(&out, inspection); err != nil {
				return Plan{}, err
			}
		}
		plan.Previews = append(plan.Previews, Preview{
			Kind:    "topology",
			ID:      topologyID,
			Title:   "Topology Preview",
			Content: strings.TrimSpace(out.String()),
		})
	}

	if datasetID := plan.Fields["dataset"]; datasetID != "" && !isDynamic(datasetID) {
		dataset, err := datasetplan.Build(root, catalog, datasetID)
		if err != nil {
			return Plan{}, err
		}
		var out bytes.Buffer
		if err := datasetplan.Render(&out, dataset); err != nil {
			return Plan{}, err
		}
		plan.Previews = append(plan.Previews, Preview{
			Kind:    "dataset",
			ID:      datasetID,
			Title:   "Dataset Preview",
			Content: strings.TrimSpace(out.String()),
		})
	}

	appendWorkload := func(workloadID, kind, title string) error {
		workload, err := workloadplan.BuildForRuntime(root, catalog, workloadID, plan.Fields["runtime"])
		if err != nil {
			return err
		}
		var out bytes.Buffer
		if err := workloadplan.Render(&out, workload); err != nil {
			return err
		}
		plan.Previews = append(plan.Previews, Preview{
			Kind:    kind,
			ID:      workloadID,
			Title:   title,
			Content: strings.TrimSpace(out.String()),
		})
		return nil
	}
	if workloadID := plan.Fields["workload"]; workloadID != "" && !isDynamic(workloadID) {
		if err := appendWorkload(workloadID, "workload", "Foreground Workload Preview"); err != nil {
			return Plan{}, err
		}
	}

	for _, workloadID := range staticWords(plan.Fields["backgrounds"]) {
		if err := appendWorkload(workloadID, "background workload", "Background Workload Preview"); err != nil {
			return Plan{}, err
		}
	}

	return plan, nil
}

func Render(w io.Writer, plan Plan) error {
	fmt.Fprintln(w, "# Experiment Plan")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Field | Value |")
	fmt.Fprintln(w, "| --- | --- |")
	writeRow(w, "Spec", plan.Spec.ID)
	writeRow(w, "Name", plan.Fields["name"])
	if runtime := plan.Fields["runtime"]; runtime != "" {
		writeRow(w, "Runtime", runtime)
	}
	writeRow(w, "Topology", plan.Fields["topology"])
	writeRow(w, "PostgreSQL config", plan.Fields["pg_config"])
	writeRow(w, "Profile", plan.Fields["profile"])
	writeRow(w, "Profile size", plan.Fields["profile_size"])
	writeRow(w, "Dataset", plan.Fields["dataset"])
	writeRow(w, "Workload", plan.Fields["workload"])
	writeRow(w, "Background workloads", plan.Fields["backgrounds"])
	writeRow(w, "Metrics", plan.Fields["metrics"])
	writeRow(w, "Snapshots", plan.Fields["snapshot"])
	writeRow(w, "State writer", plan.Fields["state_writer"])
	writeRow(w, "Run id override", plan.Fields["run_id"])
	writeRow(w, "Execution timeout", plan.Fields["timeout"])

	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Execution Phases")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Phase | Enabled | Details |")
	fmt.Fprintln(w, "| --- | --- | --- |")
	for _, phase := range plan.Phases {
		enabled := "no"
		if phase.Enabled {
			enabled = "yes"
		}
		writePhase(w, phase.Name, enabled, phase.Details)
	}
	if len(plan.Previews) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "## Embedded Previews")
		for _, preview := range plan.Previews {
			fmt.Fprintln(w)
			fmt.Fprintf(w, "### %s: %s\n", tableCell(preview.Title), tableCell(preview.ID))
			fmt.Fprintln(w)
			fmt.Fprintln(w, "```text")
			fmt.Fprintln(w, preview.Content)
			fmt.Fprintln(w, "```")
		}
	}
	return nil
}

func RenderJSON(w io.Writer, plan Plan) error {
	payload := struct {
		Spec     string            `json:"spec"`
		SpecPath string            `json:"spec_path"`
		Name     string            `json:"name"`
		Fields   map[string]string `json:"fields"`
		Phases   []Phase           `json:"phases"`
		Previews []Preview         `json:"previews,omitempty"`
	}{
		Spec:     plan.Spec.ID,
		SpecPath: plan.Spec.Path,
		Name:     plan.Fields["name"],
		Fields:   plan.Fields,
		Phases:   plan.Phases,
		Previews: plan.Previews,
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(payload)
}

func writeRow(w io.Writer, field string, value string) {
	fmt.Fprintf(w, "| %s | %s |\n", tableCell(field), tableCell(valueOr(value, "-")))
}

func writePhase(w io.Writer, phase string, enabled string, details string) {
	fmt.Fprintf(w, "| %s | %s | %s |\n", tableCell(phase), tableCell(enabled), tableCell(valueOr(details, "-")))
}

func profileSetupDetails(fields map[string]string) string {
	if fields["profile"] == "" {
		return "no profile"
	}
	return fmt.Sprintf("run `%s` `00_setup.sql` with size `%s` and seconds `%s`", fields["profile"], fields["profile_size"], fields["profile_seconds"])
}

func profileRunDetails(fields map[string]string, values map[string]string) string {
	if fields["profile"] == "" {
		return "no profile"
	}
	sql := defaultValue(values["EXPERIMENT_PROFILE_RUN_SQL"], "10_run.sql")
	return fmt.Sprintf("run `%s` `%s` with size `%s` and seconds `%s`", fields["profile"], sql, fields["profile_size"], fields["profile_seconds"])
}

func metricsDetails(fields map[string]string) string {
	if fields["metrics_samples"] != "" {
		return fmt.Sprintf("sample every `%s`s for `%s` samples", fields["metrics_interval"], fields["metrics_samples"])
	}
	return fmt.Sprintf("sample every `%s`s for `%s`s", fields["metrics_interval"], fields["metrics_duration"])
}

func backgroundDetails(fields map[string]string) string {
	if fields["backgrounds"] == "" {
		return "no background workloads"
	}
	return fmt.Sprintf("start `%s`; warmup `%s`s", fields["backgrounds"], fields["background_warmup"])
}

func scanDetails(fields map[string]string) string {
	if fields["scan_paths"] == "" {
		return "scan run directory"
	}
	return fmt.Sprintf("scan run directory plus `%s`", fields["scan_paths"])
}

func hookDetails(values map[string]string, keys ...string) string {
	var parts []string
	for _, key := range keys {
		if values[key] != "" {
			parts = append(parts, fmt.Sprintf("%s=`%s`", key, values[key]))
		}
	}
	if len(parts) == 0 {
		return "no hooks"
	}
	return strings.Join(parts, "; ")
}

func hasAny(values map[string]string, keys ...string) bool {
	for _, key := range keys {
		if values[key] != "" {
			return true
		}
	}
	return false
}

func detailOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func defaultValue(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return shellDefault(value)
}

func valueOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func shellDefault(value string) string {
	if !strings.HasPrefix(value, "${") || !strings.HasSuffix(value, "}") {
		return value
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(value, "${"), "}")
	_, fallback, ok := strings.Cut(inner, ":-")
	if !ok {
		return value
	}
	return fallback
}

func staticWords(value string) []string {
	if value == "" || isDynamic(value) {
		return nil
	}
	return strings.Fields(value)
}

func isDynamic(value string) bool {
	return strings.Contains(value, "$")
}

func tableCell(value string) string {
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "|", `\|`)
	return value
}
