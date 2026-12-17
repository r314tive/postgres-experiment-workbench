package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/runbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/warmup"
)

const warmupUsage = `pgworkbench benchmark warmup [--json] [--host-series] [--min-seconds N] [--max-seconds N]
    [--window N] [--consecutive N] [--max-slope-pct P] [--max-cv-pct P]
pgworkbench benchmark warmup verify --archive <warmup.tar.gz> [--json]
pgworkbench report warmup --archive <warmup.tar.gz> [output.html]

Check pgbench select-only TPS on a fresh native cluster. Default: 5–15 one-second probes,
4 per window, 2 consecutive windows with absolute slope ≤ 5% and population CV ≤ 10%.
Stable: run a separate 2-second measurement. Inconclusive: skip measurement.
Dataset checks read all four tables and can warm caches. Changes invalidate the run.
On macOS, --host-series adds phase-owned host samples and a two-second recovery observation.
Both are valid diagnostics, not performance decisions. No external target is accepted.`

func parseWarmup(args []string) (warmup.Policy, bool, bool, error) {
	p := warmup.DefaultPolicy()
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if seen[arg] {
			return p, false, false, fmt.Errorf("duplicate warmup option: %s", arg)
		}
		seen[arg] = true
		if arg == "--json" || arg == "--host-series" {
			continue
		}
		i++
		if i == len(args) {
			return p, false, false, fmt.Errorf("usage: %s", warmupUsage)
		}
		var err error
		switch arg {
		case "--min-seconds":
			p.MinSeconds, err = strconv.Atoi(args[i])
		case "--max-seconds":
			p.MaxSeconds, err = strconv.Atoi(args[i])
		case "--window":
			p.Window, err = strconv.Atoi(args[i])
		case "--consecutive":
			p.Consecutive, err = strconv.Atoi(args[i])
		case "--max-slope-pct":
			p.MaxSlopePct, err = strconv.ParseFloat(args[i], 64)
		case "--max-cv-pct":
			p.MaxCVPct, err = strconv.ParseFloat(args[i], 64)
		default:
			return p, false, false, fmt.Errorf("unknown warmup option: %s", arg)
		}
		if err != nil {
			return p, false, false, fmt.Errorf("%s: %w", arg, err)
		}
	}
	return p, seen["--json"], seen["--host-series"], p.Validate()
}

func runWarmup(root string, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println(warmupUsage)
		return nil
	}
	p, asJSON, host, err := parseWarmup(args)
	if err != nil {
		return err
	}
	input, err := json.Marshal(p)
	if err != nil {
		return err
	}
	d := isolatedDiagnostic{name: "warmup", specID: warmup.ID, inputFile: warmup.InputFile, input: input, spec: p.Spec(), needsPgbench: true, finish: finishWarmup}
	if host {
		if runtime.GOOS != "darwin" {
			return fmt.Errorf("--host-series requires macOS for collection; archive replay is portable")
		}
		d.specID, d.spec = warmup.HostID, p.HostSpec()
	}
	return d.run(root, asJSON)
}

type warmupSummary struct {
	warmup.Observation
	Archive  string `json:"archive"`
	Digest   string `json:"archive_digest,omitempty"`
	Report   string `json:"report,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

func loadWarmup(path string) (warmupSummary, error) {
	s := warmupSummary{Archive: path}
	err := evidencearchive.Verify(path, func(dir string) error {
		checked, err := runverify.VerifyBundle(filepath.Dir(dir), dir)
		if err != nil {
			return err
		}
		if !checked.Valid() || checked.Verdict == nil {
			return fmt.Errorf("invalid warmup bundle: %s", strings.Join(checked.Issues, "; "))
		}
		if !warmup.IsID(checked.Verdict.ExperimentSpecID) {
			return fmt.Errorf("expected a warmup archive")
		}
		manifest, err := runartifact.LoadOptionalEnv(filepath.Join(dir, "manifest.env"))
		if err != nil {
			return err
		}
		s.Observation, err = warmup.Load(dir, manifest)
		if err == nil && checked.Verdict.Status != "passed" && s.Status != warmup.Failed {
			return fmt.Errorf("experiment failed outside warmup; no valid diagnostic")
		}
		return err
	})
	if err != nil {
		return warmupSummary{}, err
	}
	return s, nil
}

func verifyWarmup(args []string) error {
	path, asJSON, err := parseArchiveOptions(args)
	if err != nil {
		return err
	}
	s, err := loadWarmup(path)
	if err != nil {
		return err
	}
	return s.print(asJSON)
}

func reportWarmupArchive(args []string) error {
	if len(args) < 2 || len(args) > 3 || args[0] != "--archive" || strings.TrimSpace(args[1]) == "" || strings.HasPrefix(args[1], "-") ||
		len(args) == 3 && (strings.TrimSpace(args[2]) == "" || strings.HasPrefix(args[2], "-")) {
		return fmt.Errorf("usage: pgworkbench report warmup --archive <warmup.tar.gz> [output.html]")
	}
	s, err := loadWarmup(args[1])
	if err != nil {
		return err
	}
	if s.Result == nil && s.Dataset == nil {
		return fmt.Errorf("warmup failed; no diagnostic to render")
	}
	output := ""
	if len(args) == 3 {
		output = args[2]
	}
	return renderMaybeFile(".", output, "Warmup report", func(w *os.File) error {
		return s.RenderHTML(w)
	})
}

func finishWarmup(workspace string, run experimentrun.Result, asJSON bool) error {
	archive := filepath.Join(workspace, "warmup.tar.gz")
	bundle, err := runbundle.Create(filepath.Join(workspace, "pack"), run.RunDir, archive)
	if err != nil {
		return fmt.Errorf("warmup bundle: %w; inspect %s/stdout.log", err, run.RunDir)
	}
	s, err := loadWarmup(archive)
	if err != nil {
		return err
	}
	s.Digest = bundle.Digest
	if s.Result != nil || s.Dataset != nil {
		s.Report = filepath.Join(workspace, "report.html")
		s.Markdown = filepath.Join(workspace, "report.md")
		if err := diagnosticFile(s.Report, s.RenderHTML); err != nil {
			return err
		}
		if err := diagnosticFile(s.Markdown, s.RenderMarkdown); err != nil {
			return err
		}
	}
	return s.print(asJSON)
}

func (s warmupSummary) print(asJSON bool) error {
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(s)
	}
	if d := s.Dataset; d != nil {
		fmt.Printf("Dataset: %s (%d checkpoints)\n", d.Status, len(d.Checkpoints))
		for _, change := range d.Changes {
			fmt.Printf("  %s\n", change)
		}
	}
	if s.Result == nil {
		fmt.Println("Warmup: failed. Inspect the run log; no measurement is available.")
	} else {
		windows := s.Result.Decision.Windows
		last := windows[len(windows)-1]
		fmt.Printf("Warmup: %s after %d probes (PostgreSQL %s)\n", s.Status, len(s.Result.TPS), s.Result.ServerVersion)
		fmt.Printf("Last window: slope %s/s, CV %s, streak %d/%d\n", warmup.PercentLabel(last.SlopePct, s.Policy.MaxSlopePct), warmup.PercentLabel(last.CVPct, s.Policy.MaxCVPct), last.Streak, s.Policy.Consecutive)
		if s.Result.MeasuredTPS != nil {
			fmt.Printf("Separate 2-second sample: %.2f TPS (local diagnostic only)\n", *s.Result.MeasuredTPS)
		} else {
			fmt.Println("No measurement: stability criteria were not met before the limit.")
		}
	}
	if h := s.Host; h != nil {
		fmt.Printf("Host sampling coverage: warmup=%s", h.Warmup.Coverage)
		if h.Measure != nil {
			fmt.Printf(", measurement=%s", h.Measure.Coverage)
		}
		fmt.Printf(", recovery=%s (diagnostic only)\n", h.Recovery.Coverage)
	}
	if s.Report != "" {
		fmt.Printf("Report: %s\nMarkdown: %s\n", s.Report, s.Markdown)
	}
	fmt.Printf("Verified archive: %s\n", s.Archive)
	return nil
}
