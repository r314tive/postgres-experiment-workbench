package runreport

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/querycheck"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
	"github.com/r314tive/postgres-experiment-workbench/internal/warmup"
)

var compareMetrics = []struct {
	label  string
	metric string
}{
	{label: "WAL bytes delta", metric: "wal_bytes"},
	{label: "Temp bytes delta", metric: "temp_bytes"},
	{label: "Tuples inserted delta", metric: "tup_inserted"},
	{label: "Tuples updated delta", metric: "tup_updated"},
	{label: "Tuples deleted delta", metric: "tup_deleted"},
}

func RenderRun(root string, input string, w io.Writer) error {
	runDir, err := runartifact.ResolveRunDir(root, input)
	if err != nil {
		return err
	}

	manifest, err := runartifact.LoadOptionalEnv(filepath.Join(runDir, "manifest.env"))
	if err != nil {
		return err
	}
	verdict, err := runartifact.LoadOptionalEnv(filepath.Join(runDir, "verdict.env"))
	if err != nil {
		return err
	}

	optional := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			fmt.Fprintf(w, "| %s | `%s` |\n", label, value)
		}
	}

	if manifest["experiment_spec_id"] == sqlreview.ID {
		checked, err := runverify.Verify(root, runDir)
		if err != nil {
			return err
		}
		if !checked.Valid() || checked.Verdict == nil {
			return fmt.Errorf("invalid review: %s", strings.Join(checked.Issues, "; "))
		}
		record, err := sqlreview.Load(runDir)
		if err != nil {
			return err
		}
		return sqlreview.Render(w, record, checked.Verdict.Status, manifest["postgres_server_version_num"])
	}
	fmt.Fprintln(w, "# Experiment Run Report")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Field | Value |")
	fmt.Fprintln(w, "| --- | --- |")
	fmt.Fprintf(w, "| Run id | `%s` |\n", manifest.Value("run_id", filepath.Base(runDir)))
	fmt.Fprintf(w, "| Status | `%s` |\n", verdict.Value("status", "missing"))
	optional("Message", verdict["message"])
	fmt.Fprintf(w, "| Started | `%s` |\n", manifest.Value("started_at", "unknown"))
	fmt.Fprintf(w, "| Finished | `%s` |\n", verdict.Value("finished_at", "unknown"))
	fmt.Fprintf(w, "| Experiment | `%s` |\n", manifest.Value("experiment_spec_id", "unknown"))
	optional("Runtime", manifest["runtime"])
	optional("PostgreSQL major", manifest["postgres_server_major"])
	fmt.Fprintf(w, "| Topology | `%s` |\n", manifest.Value("experiment_topology", "unknown"))
	fmt.Fprintf(w, "| PostgreSQL config | `%s` |\n", manifest.Value("experiment_pg_config", "unknown"))
	optional("Profile", manifest["profile"])
	optional("Dataset", manifest["dataset_spec"])
	optional("Workload", manifest["workload_spec"])
	optional("Background workloads", manifest["background_specs"])
	fmt.Fprintf(w, "| Run dir | `%s` |\n\n", runDir)

	renderRunChecks(w, verdict)
	if warmup.IsID(manifest["experiment_spec_id"]) {
		checked, err := runverify.Verify(root, runDir)
		if err != nil {
			return err
		}
		if !checked.Valid() || checked.Verdict == nil {
			return fmt.Errorf("invalid warmup run: %s", strings.Join(checked.Issues, "; "))
		}
		observation, err := warmup.Load(runDir, manifest)
		if err != nil {
			return err
		}
		if checked.Verdict.Status != "passed" && (observation.Dataset == nil || observation.Result != nil) {
			fmt.Fprintln(w, "Warmup failed. No verified measurement is available.")
			fmt.Fprintln(w)
		} else if err := observation.RenderMarkdown(w); err != nil {
			return err
		}
	}
	if manifest["experiment_spec_id"] == querycheck.ID {
		result, err := querycheck.Load(runDir)
		switch {
		case errors.Is(err, os.ErrNotExist) && verdict["status"] == "failed":
			fmt.Fprintln(w, "No SQL observation was recorded.")
			fmt.Fprintln(w)
		case err != nil:
			return err
		default:
			if err := querycheck.RenderMarkdown(w, result); err != nil {
				return err
			}
		}
	}
	if err := renderRunMetrics(w, runDir, manifest); err != nil {
		return err
	}

	fmt.Fprintln(w, "## Artifacts")
	fmt.Fprintln(w)
	if err := renderArtifactList(w, runDir, "snapshots", "Snapshots"); err != nil {
		return err
	}
	if err := renderArtifactList(w, runDir, "background", "Background Logs"); err != nil {
		return err
	}
	if err := renderArtifactList(w, runDir, "artifacts", "Extra Artifacts"); err != nil {
		return err
	}
	for _, file := range []string{"stdout.log", "workload.log", "metrics.log", "scan.log", "verdict.json"} {
		if exists(filepath.Join(runDir, file)) {
			fmt.Fprintf(w, "- `%s`\n", file)
		}
	}
	fmt.Fprintln(w)
	return nil
}

func renderRunChecks(w io.Writer, verdict runartifact.Env) {
	fmt.Fprintln(w, "## Checks")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Stage | Recorded code |")
	fmt.Fprintln(w, "| --- | --- |")
	var nonzero, incomplete []string
	for _, stage := range []struct{ label, key string }{
		{"Workload", "workload_exit"}, {"Assertion", "assert_exit"}, {"Scan", "scan_exit"},
	} {
		code := strings.TrimSpace(verdict[stage.key])
		n, err := strconv.Atoi(code)
		switch {
		case code == "":
			code = "not recorded"
			incomplete = append(incomplete, stage.label)
		case err != nil:
			code = "invalid"
			incomplete = append(incomplete, stage.label)
		case n != 0:
			nonzero = append(nonzero, stage.label)
		}
		fmt.Fprintf(w, "| %s exit | `%s` |\n", stage.label, code)
	}
	fmt.Fprintln(w)
	if len(nonzero) > 0 {
		fmt.Fprintf(w, "Nonzero exit: %s.\n\n", strings.Join(nonzero, ", "))
	}
	if len(incomplete) > 0 {
		fmt.Fprintf(w, "Missing or invalid exit code: %s.\n\n", strings.Join(incomplete, ", "))
	}
	if len(nonzero) == 0 && len(incomplete) == 0 {
		fmt.Fprintln(w, "All recorded exit codes are zero. Optional checks may not have run.")
		fmt.Fprintln(w)
	}
}

type ComparisonOptions struct {
	BaselineLabel  string
	CandidateLabel string
}

func RenderComparison(root string, baselineInput string, candidateInput string, w io.Writer) error {
	return RenderComparisonWithOptions(root, baselineInput, candidateInput, ComparisonOptions{}, w)
}

func RenderComparisonWithOptions(root string, baselineInput string, candidateInput string, options ComparisonOptions, w io.Writer) error {
	baselineDir, err := runartifact.ResolveRunDir(root, baselineInput)
	if err != nil {
		return err
	}
	candidateDir, err := runartifact.ResolveRunDir(root, candidateInput)
	if err != nil {
		return err
	}

	baselineVerdict, err := runartifact.LoadOptionalEnv(filepath.Join(baselineDir, "verdict.env"))
	if err != nil {
		return err
	}
	candidateVerdict, err := runartifact.LoadOptionalEnv(filepath.Join(candidateDir, "verdict.env"))
	if err != nil {
		return err
	}

	baselineLabel := baselineDir
	if options.BaselineLabel != "" {
		baselineLabel = options.BaselineLabel
	}
	candidateLabel := candidateDir
	if options.CandidateLabel != "" {
		candidateLabel = options.CandidateLabel
	}

	fmt.Fprintln(w, "# Run Comparison")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Field | Baseline | Candidate |")
	fmt.Fprintln(w, "| --- | --- | --- |")
	fmt.Fprintf(w, "| Run dir | `%s` | `%s` |\n", baselineLabel, candidateLabel)
	fmt.Fprintf(w, "| Status | `%s` | `%s` |\n", baselineVerdict.Value("status", "missing"), candidateVerdict.Value("status", "missing"))
	fmt.Fprintf(w, "| Message | `%s` | `%s` |\n", baselineVerdict.Value("message", ""), candidateVerdict.Value("message", ""))

	left, err := runartifact.ReadRunMetrics(baselineDir)
	if err != nil {
		return err
	}
	right, err := runartifact.ReadRunMetrics(candidateDir)
	if err != nil {
		return err
	}
	for _, metric := range compareMetrics {
		fmt.Fprintf(w, "| %s | `%s` | `%s` |\n", metric.label, left.Stats[metric.metric].DeltaText(), right.Stats[metric.metric].DeltaText())
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, scopeNote)
	for _, side := range []struct {
		label string
		data  runartifact.Metrics
	}{{"Baseline", left}, {"Candidate", right}} {
		fmt.Fprintf(w, "\n%s: %s\n", side.label, strings.Join(metricNotes(side.data), " "))
	}
	return nil
}

func renderArtifactList(w io.Writer, runDir string, subdir string, label string) error {
	files, err := runartifact.ListRelativeFiles(runDir, subdir, 20)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	fmt.Fprintf(w, "### %s\n\n", label)
	for _, file := range files {
		fmt.Fprintf(w, "- `%s`\n", file)
	}
	fmt.Fprintln(w)
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
