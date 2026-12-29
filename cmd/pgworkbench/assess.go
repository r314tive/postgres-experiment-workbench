package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
)

const handoffUsage = "pgworkbench report review --handoff <handoff.json> [--input | --compare <plan.json> | --assess <plan.json> [--json | --control <handoff.json> <plan.json>]]"

// A count of zero means comparable answers. No count means that the
// observations could not be aligned. Never include SQL or values here.
type assessmentSummary struct {
	Format             string   `json:"format"`
	RecordedVerdict    string   `json:"recorded_verdict"`
	Decision           string   `json:"decision"`
	DifferingFields    *int     `json:"differing_fields"`
	HandoffDigest      string   `json:"handoff_digest"`
	LocalPlanDigest    string   `json:"local_plan_digest"`
	IncompatibleFields []string `json:"incompatible_fields,omitempty"`
}

func summarizeAssessment(verdict string, a sqlreview.Assessment, comparable bool) assessmentSummary {
	s := assessmentSummary{Format: "pgworkbench-review-assessment-v1", RecordedVerdict: verdict, Decision: "not_comparable"}
	if !comparable {
		return s
	}
	n := len(a.Differences)
	s.DifferingFields = &n
	switch {
	case len(a.FailedOutsideChecks) != 0:
		s.Decision = "inconclusive"
	case n != 0:
		s.Decision = "contradicted"
	default:
		s.Decision = "match"
	}
	return s
}

func assessHandoff(t sqlreview.Trials, h handoff, path string, options []string) error {
	local, err := sqlreview.ReadPlan(path)
	if err != nil {
		return err
	}
	// loadHandoff and ReadPlan have validated both inputs, so a failed
	// alignment here is different from an unreadable plan or archive.
	a, err := t.Assess(h.Batch, local)
	s := summarizeAssessment(t.Status(), a, err == nil)
	if len(options) == 1 && options[0] == "--json" {
		if err != nil {
			var mismatch *sqlreview.PlanMismatch
			if !errors.As(err, &mismatch) {
				return err
			}
			s.IncompatibleFields = mismatch.Fields()
		}
		// A plan may refer to a migration whose bytes changed without
		// changing the JSON file. Bind the snapshot we actually compared.
		data, marshalErr := json.Marshal(local)
		if marshalErr != nil {
			return marshalErr
		}
		s.HandoffDigest = h.digest
		s.LocalPlanDigest = evidence.DigestBytes(data)
		if writeErr := json.NewEncoder(os.Stdout).Encode(s); writeErr != nil {
			return writeErr
		}
		if s.Decision != "match" {
			return fmt.Errorf("local assessment: %s", s.Decision)
		}
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Handoff: verified\nRecorded verdict: %s\n", t.Status())
	b.WriteString("Source: recorded observations. No SQL rerun. Who set the expectations and when is unknown.\n")
	b.WriteString("For all observed values and command tags, run report review --handoff without --assess.\n")
	if err != nil {
		return fmt.Errorf("%sLocal expectations: not comparable\n%w\nReview the plan and rerun it on a fresh cluster.", b.String(), err)
	}
	writeAssessment(&b, a, "")
	if len(options) == 0 {
		b.WriteString("Negative control: not supplied\n")
		if s.Decision != "match" {
			return errors.New(strings.TrimSuffix(b.String(), "\n"))
		}
	} else if err := assessControl(&b, a, options[1], options[2]); err != nil {
		return fmt.Errorf("%sNegative control: %w", b.String(), err)
	}
	fmt.Print(b.String())
	return nil
}

func assessControl(b *strings.Builder, a sqlreview.Assessment, archive, path string) error {
	var h handoff
	other, err := loadHandoff(archive, &h)
	if err != nil {
		return fmt.Errorf("invalid archive: %w", err)
	}
	if h.Format == legacyHandoffFormat {
		return fmt.Errorf("need two portable v3 handoffs")
	}
	plan, err := sqlreview.ReadPlan(path)
	if err != nil {
		return fmt.Errorf("invalid plan: %w", err)
	}
	c, err := other.Assess(h.Batch, plan)
	if err != nil {
		return fmt.Errorf("not comparable\n%w", err)
	}
	// Comparing each archive with its own local plan can succeed even
	// when a later difference rules out a one-migration contrast.
	fmt.Fprintf(b, "\nControl recorded verdict: %s\n", other.Status())
	writeAssessment(b, c, "  ")
	file, err := a.Contrast(c)
	if err != nil {
		return fmt.Errorf("not comparable\n%w", err)
	}
	fmt.Fprintf(b, "Control migration: %q\n", file)
	switch {
	case len(a.FailedOutsideChecks)+len(c.FailedOutsideChecks) > 0:
		return errors.New("inconclusive (failure outside the checks)")
	case len(a.Differences) != 0:
		return errors.New("inconclusive (candidate contradicts the local plan)")
	}
	writeControlTrials(b, file, plan, c.Differences)
	if len(c.Differences) == 0 {
		return errors.New("not distinguished (both match the local expectations)\nCheck which rows changed, or try a fixture that exposes the difference.")
	}
	b.WriteString("Negative control: distinguished\n")
	return nil
}

// Contrast has ruled out mismatches outside file. Count trials, not
// mismatches: a single lost row can also show up on every retry.
func writeControlTrials(b *strings.Builder, file string, plan sqlreview.Plan, differences []sqlreview.Difference) {
	mismatch := make(map[string]bool)
	for _, d := range differences {
		mismatch[d.Trial] = true
	}
	var different, same []string
	for _, id := range plan.IDs() {
		for _, step := range plan[id].Steps {
			if step.Source == nil || step.Source.File != file {
				continue
			}
			if mismatch[id] {
				different = append(different, id)
			} else {
				same = append(same, id)
			}
			break
		}
	}
	if len(different) > 0 {
		fmt.Fprintf(b, "Distinguished in: %s\n", strings.Join(different, ", "))
	}
	if len(same) > 0 {
		fmt.Fprintf(b, "Not distinguished in: %s\n", strings.Join(same, ", "))
	}
	b.WriteString("Scope: recorded checks only. One differing trial is enough.\n")
	b.WriteString("Matching setup and initial settings do not prove identical data. Check seed keys, random values and time cutoffs.\n")
}

func writeAssessment(b *strings.Builder, a sqlreview.Assessment, prefix string) {
	if len(a.FailedOutsideChecks) > 0 {
		fmt.Fprintf(b, "%sAssessment: inconclusive\n", prefix)
		fmt.Fprintf(b, "%sFailure outside the checks: %s\n", prefix, strings.Join(a.FailedOutsideChecks, ", "))
	}
	b.WriteString(prefix)
	if a.Changed {
		b.WriteString("Expectations: changed\n")
	} else {
		b.WriteString("Expectations: unchanged\n")
	}
	b.WriteString(prefix)
	if len(a.Differences) == 0 {
		b.WriteString("Local expectations: match\n")
	} else {
		b.WriteString("Local expectations: contradicted\n")
		b.WriteString(a.String())
	}
}
