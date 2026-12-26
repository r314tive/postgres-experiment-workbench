package sqlreview

import (
	"fmt"
	"io"
	"strings"
)

func (t Trials) Status() string {
	for _, v := range t {
		if v.Status != "passed" {
			return "failed"
		}
	}
	return "passed"
}

func checkLabel(requested, mismatch bool) string {
	switch {
	case !requested:
		return "not requested"
	case mismatch:
		return "mismatch"
	default:
		return "match"
	}
}

// Show counted statements in execution order, even after the first mismatch.
// Step names belong to the plan; a second statement need not be a retry.
func (v Trial) writeSummary(b *strings.Builder, id string) {
	r := v.Result
	var rowsDiffer, locksDiffer bool
	var steps strings.Builder
	firstValue := -1
	for i, s := range r.Input.Steps {
		diff := s.Expected != r.Actual[i]
		if s.ExpectedRows == nil && !diff {
			continue
		}
		fmt.Fprintf(&steps, "    %d. %s:", i+1, s.Name)
		if s.ExpectedRows != nil {
			tag := r.CommandTags[s.Name]
			n, _ := s.rowCount(tag) // Verify checked the tag.
			fmt.Fprintf(&steps, " %s (expected %d)", tag, *s.ExpectedRows)
			if n != *s.ExpectedRows {
				rowsDiffer = true
			}
		}
		if s.ExpectLock != "" {
			outcome := r.Locks[s.Name].Outcome
			fmt.Fprintf(&steps, "; probe %s", outcome)
			if outcome != s.ExpectLock {
				fmt.Fprintf(&steps, " (expected %s)", s.ExpectLock)
				locksDiffer = true
			}
			steps.WriteString(" (rolled back)")
		}
		if diff {
			if firstValue < 0 {
				firstValue = i
			}
			if s.ExpectedRows != nil {
				steps.WriteByte(';')
			}
			steps.WriteString(" value mismatch")
		}
		steps.WriteByte('\n')
	}
	cost := "not requested"
	if len(r.Costs) > 0 {
		cost = "observed (client time, cluster WAL)"
	}
	fmt.Fprintf(b, "**%s (%s)**: values %s; rows %s; probes %s; cost %s\n\n", id, v.Status,
		checkLabel(true, firstValue >= 0), checkLabel(len(r.CommandTags) > 0, rowsDiffer),
		checkLabel(len(r.Locks) > 0, locksDiffer), cost)
	fmt.Fprintf(b, "    %s\n", r.Input.Question)
	b.WriteString(steps.String())
	if firstValue >= 0 {
		fmt.Fprintf(b, "    Step %d: Expected %q; observed %q.\n", firstValue+1, r.Input.Steps[firstValue].Expected, r.Actual[firstValue])
	}
	fmt.Fprintf(b, "    Limits: %s\n\n", r.Input.Limits)
	if v.Status == "failed" {
		switch {
		case firstValue >= 0:
			b.WriteString("Next: compare the first differing value with the fixture and SQL predicate.\n\n")
		case rowsDiffer:
			b.WriteString("Next: check which rows match the write predicate at each step.\n\n")
		case locksDiffer:
			b.WriteString("Next: check both predicates and the recorded blocking edge.\n\n")
		default:
			b.WriteString("Checks matched but the run failed elsewhere. Next: inspect the run verdict and log.\n\n")
		}
	}
}

// RenderHandoff only reports verified runs. Missing evidence is an error,
// not a trial with an inferred negative observation.
func (t Trials) RenderHandoff(w io.Writer, batch string) error {
	p, err := t.Verify(batch)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# SQL change review: %s\n\n", t.Status())
	b.WriteString("Only declared checks on separate disposable clusters. No deployment approval.\n")
	b.WriteString("Source: `review/artifacts/review.json` inside each trial archive in `handoff.json`.\n")
	b.WriteString("See trial steps below for setup, SQL and any file digests.\n\n")
	ids := p.IDs()
	for _, status := range []string{"failed", "passed"} {
		for _, id := range ids {
			if t[id].Status == status {
				t[id].writeSummary(&b, id)
			}
		}
	}
	if t.Status() == "passed" {
		b.WriteString("Next: compare the local plan and SQL, then inspect the exported input before replay.\n\n")
	}
	fmt.Fprintf(&b, "Batch: %s\n", batch)
	for _, id := range ids {
		fmt.Fprintf(&b, "\n## Trial: %s\n\n", id)
		v := t[id]
		if err := Render(&b, v.Result, v.Status, v.Version); err != nil {
			return err
		}
	}
	_, err = io.WriteString(w, b.String())
	return err
}
