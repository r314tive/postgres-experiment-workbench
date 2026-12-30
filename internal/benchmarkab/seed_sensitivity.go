package benchmarkab

import (
	"fmt"
	"io"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
)

// RenderRunReport is for Run's verified results, not assertions read by
// ab-show. Run withholds the analysis on write and verification errors.
func RenderRunReport(w io.Writer, r Result) error {
	if err := RenderReport(w, r); err != nil {
		return err
	}
	return renderSeedSensitivity(w, r)
}

func renderSeedSensitivity(w io.Writer, r Result) error {
	if r.SchemaVersion != RunSchemaVersion || r.SchedulerVersion != SchedulerVersion {
		return nil
	}
	switch r.Status {
	case "passed", "failed", "inconclusive":
	default:
		return nil
	}
	s := r.Analysis.SeedSensitivity()
	if s == "" {
		return nil
	}
	if _, err := fmt.Fprintf(w, "Seed sensitivity (analysis only): %s\n", s); err != nil {
		return err
	}
	if r.Status == "inconclusive" {
		if r.Qualification.Assessment.Status != benchmarkqualify.BookendStatusRecordedPolicyPassed {
			_, err := fmt.Fprintln(w, "  A different seed cannot qualify this host.")
			return err
		}
		if r.Status != r.Analysis.Status {
			_, err := fmt.Fprintln(w, "  The run remains inconclusive for reasons outside the bootstrap.")
			return err
		}
	}
	return nil
}
