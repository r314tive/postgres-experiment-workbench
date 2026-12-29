package sqlreview

import (
	"fmt"
	"io"
	"strconv"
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

const summaryWidth = 96

// Check results are opaque text, not necessarily lists of row IDs. Keep the
// first difference visible even if the two strings have a long common prefix.
func writeObservation(b *strings.Builder, expected, actual string) {
	want, got := []rune(expected), []rune(actual)
	start := 0
	if expected != actual {
		i := 0
		for i < len(want) && i < len(got) && want[i] == got[i] {
			i++
		}
		if i >= summaryWidth {
			start = i - summaryWidth/2
		}
		fmt.Fprintf(b, " value mismatch at character %d. Expected %s;", i+1, summaryValue(want, start))
	}
	fmt.Fprintf(b, " observed %s", summaryValue(got, start))
	if start > 0 || max(len(want), len(got)) > summaryWidth {
		b.WriteString(" (truncated; see full step below)")
	}
	b.WriteByte('\n')
}

func summaryValue(value []rune, start int) string {
	end := min(len(value), start+summaryWidth)
	text := strconv.Quote(string(value[start:end]))
	if start > 0 {
		text = "…" + text
	}
	if end < len(value) {
		text += "…"
	}
	return text
}

// Show counted statements, mismatches and the final check in execution order.
// Step names belong to the plan; a second statement need not be a retry.
func (v Trial) writeSummary(b *strings.Builder, id string) {
	r := v.Result
	var valuesDiffer, rowsDiffer, locksDiffer bool
	var steps strings.Builder
	for i, s := range r.Input.Steps {
		diff := s.Expected != r.Actual[i]
		if s.ExpectedRows == nil && !diff && i != len(r.Input.Steps)-1 {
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
		if s.ExpectedRows != nil {
			steps.WriteByte(';')
		}
		valuesDiffer = valuesDiffer || diff
		writeObservation(&steps, s.Expected, r.Actual[i])
	}
	cost := "not requested"
	if len(r.Costs) > 0 {
		cost = "observed (client time, cluster WAL)"
	}
	fmt.Fprintf(b, "**%s (%s)**: values %s; rows %s; probes %s; cost %s\n\n", id, v.Status,
		checkLabel(true, valuesDiffer), checkLabel(len(r.CommandTags) > 0, rowsDiffer),
		checkLabel(len(r.Locks) > 0, locksDiffer), cost)
	fmt.Fprintf(b, "    %s\n", r.Input.Question)
	b.WriteString(steps.String())
	fmt.Fprintf(b, "    Limits: %s\n\n", r.Input.Limits)
	if v.Status == "failed" {
		switch {
		case v.FailedOutsideChecks:
			b.WriteString("The workload, log scan or review probe failed. Inspect the run verdict and log before drawing a conclusion from the checks.\n\n")
		case valuesDiffer:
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
	b.WriteString("Handoff verified. A pass means the run met the author's expectations on this fixture.\n")
	b.WriteString("Check the observed values against your own rule. Row counts alone cannot tell you which rows changed.\n")
	b.WriteString("Use `--assess` with your own plan. Add `--control` to see whether it catches a known mistake.\n\n")
	ids := p.IDs()
	for _, status := range []string{"failed", "passed"} {
		for _, id := range ids {
			if t[id].Status == status {
				t[id].writeSummary(&b, id)
			}
		}
	}
	if t.Status() == "passed" {
		b.WriteString("Next: compare your plan and SQL with `--compare`, then inspect `--input` before replay.\n\n")
	}
	b.WriteString("Source: `review/artifacts/review.json` in each trial archive. See steps below for SQL and file digests.\n\n")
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
