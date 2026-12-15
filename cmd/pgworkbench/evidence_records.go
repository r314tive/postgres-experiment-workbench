package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidencearchive"
	"github.com/r314tive/postgres-experiment-workbench/internal/releaseevidence"
)

const evidenceRecordsUsage = "usage: pgworkbench evidence records verify [--json] (--bundle <extracted-root> | --archive <file.tar.gz>) --records-dir <records-dir>"

type evidenceRecordsOptions struct {
	jsonOutput bool
	bundleRoot string
	archive    string
	recordsDir string
}

func runEvidenceRecords(writer io.Writer, args []string) error {
	if len(args) == 0 || args[0] != "verify" {
		return fmt.Errorf("%s", evidenceRecordsUsage)
	}
	options, err := parseEvidenceRecordsVerifyArgs(args[1:])
	if err != nil {
		return err
	}
	var result releaseevidence.RecordClosureVerification
	if options.archive != "" {
		err = evidencearchive.Verify(options.archive, func(root string) error {
			checked, err := releaseevidence.VerifyRecordClosure(root, options.recordsDir)
			checked.Bundle.Root = ""
			result = checked
			return err
		})
	} else {
		result, err = releaseevidence.VerifyRecordClosure(options.bundleRoot, options.recordsDir)
	}
	if err != nil {
		return err
	}
	// Archive cleanup and the final input identity check must succeed first.
	return renderEvidenceRecordsVerification(writer, options, result)
}

func parseEvidenceRecordsVerifyArgs(args []string) (evidenceRecordsOptions, error) {
	var options evidenceRecordsOptions
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		option := args[i]
		if seen[option] {
			return evidenceRecordsOptions{}, fmt.Errorf("duplicate records verify option %s", option)
		}
		seen[option] = true
		switch option {
		case "--json":
			options.jsonOutput = true
		case "--bundle", "--archive", "--records-dir":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") || strings.TrimSpace(args[i+1]) == "" ||
				(option == "--archive" && strings.HasPrefix(args[i+1], "-")) {
				return evidenceRecordsOptions{}, fmt.Errorf("%s requires a value", option)
			}
			i++
			switch option {
			case "--bundle":
				options.bundleRoot = args[i]
			case "--archive":
				options.archive = args[i]
			case "--records-dir":
				options.recordsDir = args[i]
			}
		default:
			return evidenceRecordsOptions{}, fmt.Errorf("unsupported records verify option; %s", evidenceRecordsUsage)
		}
	}
	if seen["--bundle"] == seen["--archive"] || options.recordsDir == "" {
		return evidenceRecordsOptions{}, fmt.Errorf("%s", evidenceRecordsUsage)
	}
	return options, nil
}

func renderEvidenceRecordsVerification(writer io.Writer, options evidenceRecordsOptions, result releaseevidence.RecordClosureVerification) error {
	// Do not render a success if a future verifier accidentally returns mutually
	// inconsistent integrity or trust claims. This command never authorizes a
	// release, even when every directly attached record is accounted for.
	if result.Valid && (!result.DirectRecordClosure || !result.Bundle.Valid ||
		result.Scope != "offline-direct-record-closure" || result.RemoteRechecked ||
		result.Assurance.ProducerAuthenticity != "unverified" || result.Assurance.RemoteRetention != "unverified" ||
		result.Assurance.NestedEvidence != "not-fetched" || result.Assurance.AuthorizationEligible ||
		!result.Bundle.IndexVerification.Valid || result.Bundle.IndexVerification.AuthorizationEligible ||
		result.Bundle.IndexVerification.Decision != releaseevidence.DecisionNoGo || len(result.Issues) != 0) {
		return fmt.Errorf("release record verification returned inconsistent integrity or assurance claims")
	}
	if options.jsonOutput {
		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(struct {
			releaseevidence.RecordClosureVerification
			Archive string `json:"archive,omitempty"`
		}{result, options.archive}); err != nil {
			return err
		}
	} else if result.Valid {
		if _, err := fmt.Fprintf(writer, "VALID: direct-record-closure=complete candidate=%s revision=%d head_digest=%s records=%d decision=%s\n",
			result.Bundle.Candidate.Tag, result.Bundle.HeadRevision, result.Bundle.HeadDigest, len(result.Records), result.Bundle.IndexVerification.Decision); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(writer, "scope=offline-direct-record-closure remote-rechecked=false producer=unverified retention=unverified nested-evidence=not-fetched authorization-eligible=false"); err != nil {
			return err
		}
		for _, record := range result.Records {
			if _, err := fmt.Fprintf(writer, "record: %s digest=%s bytes=%d\n", record.Name, record.Digest, record.Size); err != nil {
				return err
			}
			for _, attachment := range record.Attachments {
				if _, err := fmt.Fprintf(writer, "  revision=%d target=%s status=%s adapter=%s\n", attachment.Revision, attachment.Target, attachment.Status, attachment.Adapter); err != nil {
					return err
				}
			}
		}
	} else {
		if _, err := fmt.Fprintf(writer, "INVALID: direct-record-closure=incomplete issues=%d\n", len(result.Issues)); err != nil {
			return err
		}
		for _, issue := range result.Issues {
			if _, err := fmt.Fprintf(writer, "- %s\n", issue); err != nil {
				return err
			}
		}
	}
	if !result.Valid {
		return fmt.Errorf("release record closure verification failed: %s", strings.Join(result.Issues, "; "))
	}
	return nil
}
