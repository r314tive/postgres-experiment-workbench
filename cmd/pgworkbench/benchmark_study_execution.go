package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkstudy"
	"github.com/r314tive/postgres-experiment-workbench/internal/scenariopack"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

type studyRunCLIOptions struct {
	Run                         benchmarkstudy.Options
	JSON                        bool
	Design, Baseline, Candidate string
}

func parseStudyRunArgs(args []string) (studyRunCLIOptions, error) {
	var result studyRunCLIOptions
	seen := map[string]bool{}
	common := []string{}
	values := map[string]string{}
	for index := 0; index < len(args); index++ {
		option := args[index]
		if seen[option] {
			return result, fmt.Errorf("duplicate study option %s", option)
		}
		seen[option] = true
		switch option {
		case "--json", "--strict":
			common = append(common, option)
		case "--design", "--baseline", "--candidate", "--runtime", "--run-id", "--native-bindir", "--max-bookend-gap-seconds", "--storage-path", "--storage-label", "--client-placement", "--min-logical-cpus", "--min-memory-available-pct", "--min-storage-available-pct", "--max-load-1m-per-cpu", "--required-clocksource", "--required-governor", "--max-temperature-celsius", "--required-client-placement":
			if index+1 >= len(args) || strings.HasPrefix(args[index+1], "--") || strings.TrimSpace(args[index+1]) == "" {
				return result, fmt.Errorf("%s requires a value", option)
			}
			index++
			if option == "--design" || option == "--baseline" || option == "--candidate" {
				values[option] = args[index]
			} else {
				common = append(common, option, args[index])
			}
		default:
			return result, fmt.Errorf("unsupported study-run option %s; schedule, method, count and threshold come only from the verified design and study specs", option)
		}
	}
	for _, option := range []string{"--design", "--baseline", "--candidate"} {
		if values[option] == "" {
			return result, fmt.Errorf("required study option %s is missing", option)
		}
	}
	// Reuse only the explicitly allowlisted runtime and qualification parser.
	// Legacy A/A bootstrap, confidence, seed and subject flags never reach it.
	parsed, inputs, err := parseBenchmarkAARunArgs(common)
	if err != nil {
		return result, err
	}
	if len(inputs) != 0 {
		return result, fmt.Errorf("study-run does not accept positional inputs")
	}
	result.JSON = parsed.JSON
	result.Design, result.Baseline, result.Candidate = values["--design"], values["--baseline"], values["--candidate"]
	result.Run = benchmarkstudy.Options{RunID: parsed.Run.RunID, Runtime: parsed.Run.Runtime, Qualification: parsed.Run.Qualification, MaxBookendGapSeconds: parsed.Run.MaxBookendGapSeconds, SeriesOptions: parsed.Run.SeriesOptions}
	return result, nil
}

func runBenchmarkStudy(root string, catalog speccatalog.Catalog, args []string) error {
	options, err := parseStudyRunArgs(args)
	if err != nil {
		return err
	}
	pack, err := scenariopack.ValidateForEngine(root, version)
	if err != nil {
		return fmt.Errorf("validate scenario pack: %w", err)
	}
	if pack.EngineCompatibility != nil && pack.EngineCompatibility.Status != scenariopack.EngineCompatibleRelease {
		printEngineCompatibility(os.Stderr, pack.EngineCompatibility)
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	runtimeName, bindir, err := resolveCLIRuntimeAndNativeBindir(options.Run.Runtime, options.Run.SeriesOptions.NativeBindir)
	if err != nil {
		return err
	}
	commandOutput := io.Writer(os.Stdout)
	if options.JSON {
		commandOutput = os.Stderr
	}
	options.Run.Runtime = runtimeName
	options.Run.SeriesOptions = benchmarkrun.Options{Runtime: runtimeName, NativeBindir: bindir, EngineVersion: version, EngineCommit: commit, PackID: pack.ID, PackVersion: pack.Version, PackDigest: pack.Digest, BinaryPath: binary, Stdout: commandOutput, Stderr: os.Stderr}
	options.Run.Stdout, options.Run.Stderr = commandOutput, os.Stderr
	result, runErr := benchmarkstudy.Run(root, catalog, options.Design, options.Baseline, options.Candidate, options.Run)
	return renderStudyRunResult(os.Stdout, options.JSON, result, runErr)
}

func renderStudyRunResult(writer io.Writer, jsonOutput bool, result benchmarkstudy.Result, runErr error) error {
	if runErr != nil && result.Status == "completed" {
		return fmt.Errorf("study completion was not independently confirmed: %w", runErr)
	}
	if result.SchemaVersion != benchmarkstudy.RunSchemaVersion || result.ArtifactDir == "" {
		return errors.Join(runErr, fmt.Errorf("study did not produce a finalized result; any reserved execution prefix remains diagnostic only"))
	}
	if info, err := os.Lstat(filepath.Join(result.ArtifactDir, "result.json")); err != nil || !info.Mode().IsRegular() {
		return errors.Join(runErr, fmt.Errorf("study result was not persisted"))
	}
	var renderErr error
	if jsonOutput {
		renderErr = benchmarkstudy.RenderResultJSON(writer, result)
	} else {
		renderErr = benchmarkstudy.RenderResult(writer, result)
	}
	return errors.Join(runErr, renderErr)
}

func runBenchmarkStudyVerify(root string, args []string) error {
	for _, arg := range args {
		if arg == "--bundle" {
			return runBenchmarkStudyBundleVerify(root, args)
		}
	}
	jsonOutput, inputs, err := parseAAShowArgs(args)
	if err != nil {
		return err
	}
	if len(inputs) != 1 {
		return fmt.Errorf("usage: pgworkbench benchmark study-verify [--json] <study-dir-or-id>")
	}
	checked, err := benchmarkstudy.Verify(root, inputs[0])
	if err != nil {
		return err
	}
	if jsonOutput {
		if err := benchmarkstudy.RenderResultJSON(os.Stdout, checked); err != nil {
			return err
		}
	} else if checked.IsValid() && checked.Result != nil {
		fmt.Fprintf(os.Stdout, "VALID: study=%s status=%s decision=%s (local recorded evidence; model-conditional)\n", checked.Result.RunID, checked.Result.Status, checked.Result.Decision)
	} else {
		fmt.Fprintf(os.Stdout, "INVALID: %s\n", strings.Join(checked.Issues, "; "))
	}
	if !checked.IsValid() {
		return fmt.Errorf("study verification failed")
	}
	return nil
}
