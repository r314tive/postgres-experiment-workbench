package benchmarkab

import (
	"fmt"
	"io"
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
	_, err := fmt.Fprintf(w, "Seed sensitivity (analysis only, not host qualification): %s\n", s)
	return err
}
