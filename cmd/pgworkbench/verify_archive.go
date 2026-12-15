package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkstudy"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/releaseevidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
)

func hasArchiveOption(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "--archive":
			return true
		}
	}
	return false
}

func parseArchiveOptions(args []string) (path string, asJSON bool, err error) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			if asJSON {
				return "", false, fmt.Errorf("duplicate --json")
			}
			asJSON = true
		case "--archive":
			if path != "" || i+1 == len(args) || strings.HasPrefix(args[i+1], "-") || strings.TrimSpace(args[i+1]) == "" {
				return "", false, fmt.Errorf("--archive requires exactly one archive path")
			}
			i++
			path = args[i]
		default:
			return "", false, fmt.Errorf("expected [--json] --archive <file.tar.gz>")
		}
	}
	if path == "" {
		return "", false, fmt.Errorf("missing --archive <file.tar.gz>")
	}
	return path, asJSON, nil
}

// Keep disposable paths and unverified verdicts out of the public result.
type archiveVerification struct {
	Archive  string   `json:"archive"`
	Kind     string   `json:"kind"`
	Valid    bool     `json:"valid"`
	RunID    string   `json:"run_id,omitempty"`
	Status   string   `json:"status,omitempty"`
	Decision string   `json:"decision,omitempty"`
	Issues   []string `json:"issues"`
}

func verifyReleaseArchive(out io.Writer, args []string) error {
	path, asJSON, err := parseArchiveOptions(args)
	if err != nil {
		return err
	}
	var checked releaseevidence.BundleVerification
	err = evidencearchive.Verify(path, func(dir string) error {
		var verifyErr error
		checked, verifyErr = releaseevidence.VerifyBundle(dir)
		return verifyErr
	})
	if err != nil {
		return err
	}
	checked.Root = ""
	if asJSON {
		err = json.NewEncoder(out).Encode(struct {
			Archive string `json:"archive"`
			releaseevidence.BundleVerification
		}{path, checked})
		if err != nil {
			return err
		}
	}
	if !checked.Valid {
		return fmt.Errorf("invalid release evidence archive: %s", strings.Join(checked.Issues, "; "))
	}
	if asJSON {
		return nil
	}
	index := checked.IndexVerification
	_, err = fmt.Fprintf(out, "VALID: release evidence archive=%q candidate=%s revision=%d head_digest=%s records=%d status=%s decision=%s assurance=%s authorization_eligible=%t\n",
		path, checked.Candidate.Tag, checked.HeadRevision, checked.HeadDigest, checked.Records, index.Status, index.Decision, index.AssuranceStatus, index.AuthorizationEligible)
	return err
}

func verifyEvidenceArchive(out io.Writer, command string, args []string) error {
	path, asJSON, err := parseArchiveOptions(args)
	if err != nil {
		return err
	}
	result := archiveVerification{Archive: path, Kind: "run", Issues: []string{}}
	if command == "benchmark" {
		result.Kind = "benchmark-study"
	}
	err = evidencearchive.Verify(path, func(dir string) error {
		if command == "benchmark" {
			checked, err := benchmarkstudy.VerifyBundle(dir)
			if err != nil {
				return err
			}
			if !checked.IsValid() || checked.Study == nil || checked.Study.Result == nil {
				return fmt.Errorf("invalid study bundle: %s", strings.Join(checked.Issues, "; "))
			}
			study := checked.Study.Result
			result.RunID, result.Status, result.Decision = study.RunID, study.Status, study.Decision
			return nil
		}
		checked, err := runverify.VerifyBundle(filepath.Dir(dir), dir)
		if err != nil {
			return err
		}
		if !checked.Valid() || checked.Verdict == nil {
			return fmt.Errorf("invalid run bundle: %s", strings.Join(checked.Issues, "; "))
		}
		result.RunID, result.Status = checked.Verdict.RunID, checked.Verdict.Status
		return nil
	})
	if err != nil {
		result.RunID, result.Status, result.Decision = "", "", ""
		result.Issues = append(result.Issues, err.Error())
	} else {
		result.Valid = true
	}
	if asJSON {
		return errors.Join(err, json.NewEncoder(out).Encode(result))
	}
	if err != nil {
		return err
	}
	if command == "benchmark" {
		_, err = fmt.Fprintf(out, "VALID: study archive run_id=%q status=%s decision=%s (model-conditional)\n", result.RunID, result.Status, result.Decision)
	} else {
		_, err = fmt.Fprintf(out, "VALID: run archive run_id=%q status=%s\n", result.RunID, result.Status)
	}
	return err
}
