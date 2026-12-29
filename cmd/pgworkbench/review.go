package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
	"github.com/r314tive/postgres-experiment-workbench/internal/runbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
)

func runReview(root string, args []string) error {
	if len(args) == 2 && args[0] == "--handoff" {
		if !handoffPlatform(runtime.GOOS, runtime.GOARCH) {
			return fmt.Errorf("creating a review handoff requires macOS (arm64 or amd64)")
		}
		return runHandoff(root, args[1], runReviewInput)
	}
	const usage = "pgworkbench review <review.json> | pgworkbench review --handoff <plan.json> (macOS)"
	if len(args) != 1 || args[0] == "--handoff" {
		return fmt.Errorf("usage: %s", usage)
	}
	if args[0] == "--help" {
		fmt.Println(usage + "\nOnly run trusted SQL. The archive includes every step, check and result. Never include secrets.")
		return nil
	}
	in, err := sqlreview.ReadScenario(args[0])
	if err != nil {
		return err
	}
	return runReviewInput(root, in, finishReview)
}

type reviewFinish func(string, experimentrun.Result, bool) error

func runReviewInput(root string, in sqlreview.Input, finish reviewFinish) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	d := isolatedDiagnostic{name: "review", specID: sqlreview.ID, inputFile: sqlreview.InputFile, input: data, spec: in.Spec(), finish: finish}
	return d.run(root, false)
}

func loadReview(path string) (sqlreview.Result, string, string, error) {
	t, err := readReview(path, nil)
	return t.Result, t.Status, t.Version, err
}

func readReview(path string, portable []byte) (sqlreview.Trial, error) {
	var t sqlreview.Trial
	err := evidencearchive.Verify(path, func(dir string) error {
		checked, err := runverify.VerifyBundle(filepath.Dir(dir), dir)
		if err != nil {
			return err
		}
		if !checked.Valid() || checked.Verdict == nil || checked.Verdict.ExperimentSpecID != sqlreview.ID {
			return fmt.Errorf("invalid SQL review archive: %s", strings.Join(checked.Issues, "; "))
		}
		v := checked.Verdict
		t.Status = v.Status
		// __review_probe exits 1 on a mismatch. A complete observation
		// file can also survive an abnormal exit after the final write.
		t.FailedOutsideChecks = v.WorkloadExit != 0 || v.ScanExit != 0 ||
			(v.AssertExit != 0 && v.AssertExit != 1)
		manifest, err := runartifact.LoadOptionalEnv(filepath.Join(dir, "manifest.env"))
		if err != nil {
			return err
		}
		t.Version = manifest["postgres_server_version_num"]
		t.Arch = manifest["runtime_arch"]
		t.Commit = manifest["engine_commit"]
		t.Result, err = sqlreview.Load(dir)
		if err == nil && portable != nil {
			err = checkPortableReview(portable, manifest, *checked.Verdict, t.Result)
		}
		return err
	})
	return t, err
}

// Export reviewed input, never execute anything directly from an archive.
func reportReview(args []string) error {
	if len(args) >= 2 && args[0] == "--handoff" {
		return reportHandoff(args[1:])
	}
	if len(args) < 2 || len(args) > 4 || args[0] != "--archive" || len(args) == 3 && args[2] != "--input" || len(args) == 4 && (args[2] != "--compare" || args[3] == "") {
		return fmt.Errorf("usage: pgworkbench report review --archive <review.tar.gz> [--input | --compare <review.json>]")
	}
	r, status, serverVersion, err := loadReview(args[1])
	if err != nil {
		return err
	}
	if len(args) == 4 {
		if err := r.Input.CompareSources(args[3]); err != nil {
			return fmt.Errorf("sources not confirmed (recorded SQL verdict: %s): %w", status, err)
		}
		fmt.Printf("Sources: match\nRecorded SQL verdict: %s\n", status)
		return nil
	}
	if len(args) == 3 {
		r.Input.TrialBinding = ""
		// Replay has no local files. Never attribute it to the old paths.
		for i := range r.Input.Steps {
			r.Input.Steps[i].Source = nil
		}
		return json.NewEncoder(os.Stdout).Encode(r.Input)
	}
	return sqlreview.Render(os.Stdout, r, status, serverVersion)
}

func finishReview(workspace string, run experimentrun.Result, _ bool) error {
	archive := filepath.Join(workspace, "review.tar.gz")
	report := filepath.Join(workspace, "report.md")
	pack := filepath.Join(workspace, "pack")
	checked, err := runverify.Verify(pack, run.RunDir)
	if err != nil {
		return err
	}
	if !checked.Valid() {
		return fmt.Errorf("no verified review: %s; inspect %s/stdout.log", strings.Join(checked.Issues, "; "), run.RunDir)
	}
	if _, err := runbundle.Create(pack, run.RunDir, archive); err != nil {
		return err
	}
	r, status, serverVersion, err := loadReview(archive)
	if err != nil {
		return err
	}
	if err := diagnosticFile(report, func(w io.Writer) error { return sqlreview.Render(w, r, status, serverVersion) }); err != nil {
		return err
	}
	label := "Archive"
	if r.Input.TrialBinding != "" {
		label = "Private trial archive"
	}
	fmt.Printf("Review: %s\nReport: %s\n%s: %s\n", status, report, label, archive)
	return nil
}
