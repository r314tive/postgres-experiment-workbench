package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/sqlreview"
)

const handoffUsage = "pgworkbench report review --handoff <handoff.json> [--input | --compare <plan.json> | --assess <plan.json> [--control <handoff.json> <plan.json>]]"

func assessHandoff(t sqlreview.Trials, batch, path string, control []string) error {
	local, err := sqlreview.ReadPlan(path)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Handoff: verified\nRecorded verdict: %s\n", t.Status())
	b.WriteString("Source: recorded observations. No SQL rerun. Who set the expectations and when is unknown.\n")
	a, err := t.Assess(batch, local)
	if err != nil {
		return fmt.Errorf("%sLocal expectations: not comparable\n%w\nReview the plan and rerun it on a fresh cluster.", b.String(), err)
	}
	writeAssessment(&b, a, "")
	if len(control) == 0 {
		b.WriteString("Negative control: not supplied\n")
		if len(a.Differences) != 0 || len(a.FailedOutsideChecks) != 0 {
			return errors.New(strings.TrimSuffix(b.String(), "\n"))
		}
	} else if err := assessControl(&b, a, control[1], control[2]); err != nil {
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
	if h.Format != handoffFormat {
		return fmt.Errorf("need two portable v2 handoffs")
	}
	plan, err := sqlreview.ReadPlan(path)
	if err != nil {
		return fmt.Errorf("invalid plan: %w", err)
	}
	c, err := other.Assess(h.Batch, plan)
	if err != nil {
		return fmt.Errorf("not comparable\n%w", err)
	}
	file, err := a.Contrast(c)
	if err != nil {
		return fmt.Errorf("not comparable\n%w", err)
	}
	fmt.Fprintf(b, "\nControl migration: %q\nControl recorded verdict: %s\n", file, other.Status())
	writeAssessment(b, c, "  ")
	switch {
	case len(a.FailedOutsideChecks)+len(c.FailedOutsideChecks) > 0:
		return errors.New("inconclusive (failure outside the checks)")
	case len(a.Differences) != 0:
		return errors.New("inconclusive (candidate contradicts the local plan)")
	case len(c.Differences) == 0:
		return errors.New("not distinguished (both match the local expectations)\nCheck which rows changed, or try a fixture that exposes the difference.")
	default:
		b.WriteString("Negative control: distinguished\n")
		return nil
	}
}

func writeAssessment(b *strings.Builder, a sqlreview.Assessment, prefix string) {
	if len(a.FailedOutsideChecks) > 0 {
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
