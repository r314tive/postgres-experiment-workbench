package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/querycheck"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/runbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/runreport"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const queryUsage = "pgworkbench query <file.sql> [--expect VALUE] [--work-mem 64kB,16MB] [--json]"

func queryInput(args []string) (querycheck.Input, bool, error) {
	var file, mem string
	var expected *string
	var asJSON bool
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--json" && !asJSON:
			asJSON = true
		case arg == "--expect" && expected == nil && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--"):
			i++
			expected = &args[i]
		case strings.HasPrefix(arg, "--expect=") && expected == nil:
			value := strings.TrimPrefix(arg, "--expect=")
			expected = &value
		case arg == "--work-mem" && mem == "" && i+1 < len(args) && args[i+1] != "":
			i++
			mem = args[i]
		case file == "" && !strings.HasPrefix(arg, "-"):
			file = arg
		default:
			return querycheck.Input{}, false, fmt.Errorf("usage: %s", queryUsage)
		}
	}
	if file == "" {
		return querycheck.Input{}, false, fmt.Errorf("usage: %s", queryUsage)
	}
	if mem == "" {
		mem = "4MB"
	}
	data, err := strictjson.ReadFile(file, querycheck.MaxSQL)
	if err != nil {
		return querycheck.Input{}, false, fmt.Errorf("read SQL file %q (expected a regular file up to 32 KiB): %w", file, err)
	}
	in, err := querycheck.New(string(data), expected, mem)
	return in, asJSON, err
}

func runQuery(root string, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println(queryUsage)
		fmt.Println("Run one trusted scalar SELECT on smoke.items (10,000 rows) in a new local PostgreSQL cluster.")
		fmt.Println("Default work_mem: 4MB. The query runs twice per setting: result, then EXPLAIN ANALYZE.")
		fmt.Println("SQL and values are stored in the report and archive. Do not include secrets.")
		return nil
	}
	in, asJSON, err := queryInput(args)
	if err != nil {
		return err
	}
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	def := isolatedDiagnostic{
		name: "query", specID: querycheck.ID, inputFile: querycheck.InputFile,
		input: data, spec: in.Spec(), finish: finishQuery,
	}
	return def.run(root, asJSON)
}

// Detached EXPLAIN data is never accepted as a verified run archive.
func reportQueryCoverage(w io.Writer, args []string) error {
	asJSON := len(args) > 4 && args[len(args)-1] == "--json"
	if asJSON {
		args = args[:len(args)-1]
	}
	showConditions := len(args) == 5 && args[4] == "--show-conditions"
	if (len(args) != 4 && !showConditions) || args[0] != "--explain" || args[1] == "" || args[2] != "--node" {
		return fmt.Errorf("usage: pgworkbench report query --explain <plan.json> --node <path> [--show-conditions] [--json]")
	}
	c, err := querycheck.ReadCoverage(args[1], args[3], showConditions)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(w).Encode(struct {
			Source string `json:"source"`
			querycheck.Coverage
		}{"unverified-explain", c})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Node %s: %q", c.Path, c.Node)
	if c.Relation != "" {
		fmt.Fprintf(&b, " on %q", c.Relation)
	}
	if showConditions {
		if c.Alias != "" {
			fmt.Fprintf(&b, "\nAlias: %q", c.Alias)
		}
		for _, cond := range c.Conditions {
			fmt.Fprintf(&b, "\n%s: %q", cond.Field, cond.Expression)
		}
		if len(c.Conditions) == 0 {
			b.WriteString("\nNo listed conditions on this node.")
		}
	}
	fmt.Fprintf(&b, "\nExecuted: %s", c.Executed)
	if c.Loops != "" {
		fmt.Fprintf(&b, " (loops: %s)", c.Loops)
	}
	fmt.Fprintf(&b, "\nWorker executed this node: %s\n%s\n", c.Worker, c.Reason)
	if c.GatherPath != "" {
		count := func(n string) string {
			if n == "" {
				return "unknown"
			}
			return n
		}
		fmt.Fprintf(&b, "Gather scope %s: loops %s, planned %s, launched %s\n", c.GatherPath, count(c.GatherLoops), count(c.Planned), count(c.Launched))
	}
	fmt.Fprintf(&b, "Source: supplied EXPLAIN, unverified (sha256:%s). No SQL run.\n", c.Digest)
	_, err = io.WriteString(w, b.String())
	return err
}

// Load the verified snapshot only. Never run SQL or serve HTML from the
// archive, and do not publish output until archive verification has finished.
func reportQueryArchive(args []string) error {
	if len(args) < 2 || len(args) > 3 || args[0] != "--archive" || args[1] == "" {
		return fmt.Errorf("usage: pgworkbench report query --archive <query.tar.gz> [output.html]")
	}
	result, environment, err := loadQueryArchive(args[1])
	if err != nil {
		return err
	}
	output := ""
	if len(args) == 3 {
		output = args[2]
	}
	return renderMaybeFile(".", output, "SQL report", func(w *os.File) error { return querycheck.RenderHTML(w, result, environment) })
}

func loadQueryArchive(path string) (querycheck.Result, string, error) {
	var result querycheck.Result
	var environment string
	err := evidencearchive.Verify(path, func(dir string) error {
		checked, err := runverify.VerifyBundle(filepath.Dir(dir), dir)
		if err != nil {
			return err
		}
		if !checked.Valid() || checked.Verdict == nil {
			return fmt.Errorf("invalid run bundle: %s", strings.Join(checked.Issues, "; "))
		}
		if checked.Verdict.ExperimentSpecID != querycheck.ID {
			return fmt.Errorf("expected a query archive")
		}
		manifest, err := runartifact.LoadOptionalEnv(filepath.Join(dir, "manifest.env"))
		if err != nil {
			return err
		}
		if num, err := strconv.Atoi(manifest["postgres_server_version_num"]); err == nil && num >= 100000 {
			environment = fmt.Sprintf("PostgreSQL %d.%d · %s/%s · %s · smoke.items (small)", num/10000, num%10000, manifest["runtime_os"], manifest["runtime_arch"], manifest["started_at"])
		}
		result, err = querycheck.Load(dir)
		if err == nil && checked.Verdict.Status == "failed" && result.Failure == "" {
			return fmt.Errorf("run failed outside the SQL check; inspect the run verdict")
		}
		return err
	})
	return result, environment, err
}

type querySummary struct {
	Comparison *querycheck.Comparison `json:"comparison,omitempty"`
	Status     string                 `json:"status"`
	Result     querycheck.Result      `json:"result"`
	Report     string                 `json:"report"`
	Markdown   string                 `json:"markdown"`
	Archive    string                 `json:"archive"`
	Digest     string                 `json:"archive_digest"`
}

func finishQuery(workspace string, run experimentrun.Result, asJSON bool) error {
	pack := filepath.Join(workspace, "pack")
	checked, err := runverify.Verify(pack, run.RunDir)
	if err != nil {
		return err
	}
	if !checked.Valid() {
		return fmt.Errorf("query verification failed: %s; inspect %s/stdout.log", strings.Join(checked.Issues, "; "), run.RunDir)
	}
	summary := querySummary{
		Status: run.Status,
		Report: filepath.Join(workspace, "report.html"), Markdown: filepath.Join(workspace, "report.md"),
		Archive: filepath.Join(workspace, "query.tar.gz"),
	}
	bundled, err := runbundle.Create(pack, run.RunDir, summary.Archive)
	if err != nil {
		return err
	}
	result, environment, err := loadQueryArchive(summary.Archive)
	if err != nil {
		return err
	}
	summary.Result = result
	summary.Comparison, err = querycheck.Compare(result)
	if err != nil {
		return err
	}
	if err := diagnosticFile(summary.Markdown, func(w io.Writer) error { return runreport.RenderRun(pack, run.RunDir, w) }); err != nil {
		return err
	}
	if err := diagnosticFile(summary.Report, func(w io.Writer) error { return querycheck.RenderHTML(w, result, environment) }); err != nil {
		return err
	}
	summary.Digest = bundled.Digest
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(summary)
	}
	fmt.Printf("SQL check: %s\n", run.Status)
	if result.Input.Expected != nil {
		fmt.Printf("Expected: %q\n", *result.Input.Expected)
	} else {
		fmt.Println("Expected: not specified")
	}
	for _, o := range result.Observations {
		fmt.Printf("work_mem=%dkB: %q\n", o.WorkMemKB, o.Value)
	}
	if result.Failure != "" {
		fmt.Printf("Reason: %q\n", result.Failure)
	}
	if c := summary.Comparison; c != nil {
		fmt.Printf("What changed · %d kB → %d kB\n", c.FromKB, c.ToKB)
		for _, f := range c.Findings {
			fmt.Printf("  Node %s: %s\n", f.Node, f.Text)
		}
		if c.Omitted > 0 {
			fmt.Printf("  %d more changes. See the full plans.\n", c.Omitted)
		}
	}
	fmt.Printf("Report: %s\nMarkdown: %s\nVerified archive: %s\n", summary.Report, summary.Markdown, summary.Archive)
	return nil
}
