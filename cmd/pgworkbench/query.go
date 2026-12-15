package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/querycheck"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/runbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/runreport"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/scenariopack"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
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
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	bindir, err := queryBindir()
	if err != nil {
		return err
	}
	generated := filepath.Join(root, "generated")
	if err := os.Mkdir(generated, 0755); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := os.Lstat(generated); err != nil || !info.IsDir() {
		return fmt.Errorf("generated must be a real directory")
	}
	workspace, err := os.MkdirTemp(generated, "query.")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Workspace:", workspace)
	pack := filepath.Join(workspace, "pack")
	if _, err := scenariopack.Copy(root, pack); err != nil {
		return err
	}
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if err := queryFile(filepath.Join(pack, querycheck.InputFile), func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
		return err
	}
	if err := queryFile(filepath.Join(pack, "experiments", querycheck.ID+".env"), func(w io.Writer) error { _, err := w.Write(in.Spec()); return err }); err != nil {
		return err
	}
	inspection, err := scenariopack.ValidateForEngine(pack, version)
	if err != nil {
		return err
	}
	env, err := queryEnv(pack, bindir)
	if err != nil {
		return err
	}
	control, err := evidence.DigestFile(filepath.Join(bindir, "pg_ctl"))
	if err != nil {
		return err
	}
	result, runErr := experimentrun.Run(pack, speccatalog.New(pack), querycheck.ID, experimentrun.Options{
		Runtime: "native", RunID: "query", BinaryPath: binary, EngineVersion: version, EngineCommit: commit,
		PackID: inspection.ID, PackVersion: inspection.Version, PackDigest: inspection.Digest,
		Env: env, ExactEnvironment: true, ExecutionTimeout: 3 * time.Minute, Stdout: os.Stderr, Stderr: os.Stderr,
	})
	if err := stopQuery(pack, bindir, env, control); err != nil {
		return errors.Join(runErr, err)
	}
	if result.RunDir == "" {
		return errors.Join(runErr, fmt.Errorf("query did not start"))
	}
	return errors.Join(runErr, finishQuery(workspace, result, asJSON))
}

func queryFile(path string, render func(io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	renderErr := render(f)
	return errors.Join(renderErr, f.Close())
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

func queryBindir() (string, error) {
	dir := os.Getenv("PGWORKBENCH_NATIVE_BINDIR")
	if dir == "" {
		cmd := exec.Command("pg_config", "--bindir")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("set PGWORKBENCH_NATIVE_BINDIR to a PostgreSQL server bin directory: %w", err)
		}
		dir = strings.TrimSpace(string(out))
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("PGWORKBENCH_NATIVE_BINDIR must be absolute")
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	for _, tool := range []string{"pg_ctl", "initdb", "psql", "postgres"} {
		if _, err := exec.LookPath(filepath.Join(dir, tool)); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func queryEnv(pack, bindir string) ([]string, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		return nil, err
	}
	// native_runtime.sh independently refuses an occupied port during startup.
	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, err
	}
	return []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "PGWORKBENCH_NATIVE_BINDIR=" + bindir,
		"PGWORKBENCH_RUNTIME=native", "PGWORKBENCH_ROOT=" + pack, "ENV_FILE=.env.example",
		"POSTGRES_HOST=127.0.0.1", "POSTGRES_PORT=" + strconv.Itoa(port), "POSTGRES_USER=postgres",
		"POSTGRES_DB=pg_experiment_workbench", "POSTGRES_PASSWORD=" + hex.EncodeToString(secret[:]),
	}, nil
}

func stopQuery(pack, bindir string, env []string, control string) error {
	if digest, err := evidence.DigestFile(filepath.Join(bindir, "pg_ctl")); err != nil || digest != control {
		return fmt.Errorf("pg_ctl changed; inspect %s/.tmp/native/single with the original tools", pack)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for _, action := range []string{"down", "status"} {
		cmd := exec.CommandContext(ctx, filepath.Join(pack, "scripts", "runtime.sh"), action, "single")
		cmd.Dir = pack
		cmd.Env = env
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("query server %s failed: %w", action, err)
		}
		if action == "status" {
			status := "\n" + string(out) + "\n"
			if !strings.Contains(status, "\nstate=stopped\n") && !strings.Contains(status, "\nstate=not-initialized\n") {
				return fmt.Errorf("cannot confirm query server shutdown: %s", out)
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(pack, ".tmp", "native", "single", "data", "postmaster.pid")); !os.IsNotExist(err) {
		return fmt.Errorf("cannot confirm query server shutdown: check %s/.tmp/native/single", pack)
	}
	return nil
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
	if err := queryFile(summary.Markdown, func(w io.Writer) error { return runreport.RenderRun(pack, run.RunDir, w) }); err != nil {
		return err
	}
	if err := queryFile(summary.Report, func(w io.Writer) error { return querycheck.RenderHTML(w, result, environment) }); err != nil {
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
