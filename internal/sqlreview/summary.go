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

// RenderHandoff only reports verified runs. Missing evidence is an error,
// not a trial with an inferred negative observation.
func (t Trials) RenderHandoff(w io.Writer, batch string) error {
	p, err := t.Verify(batch)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# SQL change review: %s\n\n", t.Status())
	for _, id := range p.IDs() {
		v := t[id]
		if v.Status != "failed" {
			continue
		}
		r := v.Result
		fmt.Fprintf(&b, "## %s failed\n\n", id)
		found := false
		for i, s := range r.Input.Steps {
			if r.stepMatches(i) {
				continue
			}
			found = true
			fmt.Fprintf(&b, "    Step %d: %s\n", i+1, s.Name)
			next := "Check the fixture and the SQL predicate against the expected result."
			if s.Expected != r.Actual[i] {
				fmt.Fprintf(&b, "    Expected %q; observed %q.\n", s.Expected, r.Actual[i])
			}
			if s.ExpectedRows != nil {
				rows, _ := s.rowCount(r.CommandTags[s.Name])
				if rows != *s.ExpectedRows {
					fmt.Fprintf(&b, "    Expected %d affected rows; observed %s.\n", *s.ExpectedRows, r.CommandTags[s.Name])
					next = "Check which rows still match the write predicate, including on retry."
				}
			}
			if s.ExpectLock != "" && s.ExpectLock != r.Locks[s.Name].Outcome {
				l := r.Locks[s.Name]
				fmt.Fprintf(&b, "    Expected %s; observed %s (probe %d, blockers %s).\n", s.ExpectLock, l.Outcome, l.Probe, l.Blockers)
				next = "Check both predicates and the recorded blocking edge before changing the schedule."
			}
			fmt.Fprintf(&b, "    Limits: %s\n    Next: %s\n\n", r.Input.Limits, next)
			break
		}
		if !found {
			b.WriteString("Checks matched but the run failed elsewhere. Inspect the run verdict and log.\n\n")
		}
	}
	b.WriteString("Each trial used a separate disposable cluster. No deployment approval.\n\n")
	if t.Status() == "passed" {
		b.WriteString("Next: compare the local plan and SQL, then inspect the exported input before replay.\n\n")
	}
	for _, id := range p.IDs() {
		r := t[id].Result
		state, lock, cost := "match", "not requested", "not requested"
		for i, s := range r.Input.Steps {
			if s.Expected != r.Actual[i] {
				state = "mismatch"
			}
			if s.ExpectedRows != nil {
				rows, _ := s.rowCount(r.CommandTags[s.Name])
				if rows != *s.ExpectedRows {
					state = "mismatch"
				}
			}
			if s.ExpectLock != "" && lock != "mismatch" {
				lock = "match"
				if s.ExpectLock != r.Locks[s.Name].Outcome {
					lock = "mismatch"
				}
			}
			if s.MeasureCost {
				cost = "observed"
			}
		}
		fmt.Fprintf(&b, "- %s (%s): correctness %s; concurrency %s; cost %s.\n", id, t[id].Status, state, lock, cost)
	}
	fmt.Fprintf(&b, "\nBatch: %s\n", batch)
	for _, id := range p.IDs() {
		fmt.Fprintf(&b, "\n## Trial: %s\n\n", id)
		v := t[id]
		if err := Render(&b, v.Result, v.Status, v.Version); err != nil {
			return err
		}
	}
	_, err = io.WriteString(w, b.String())
	return err
}
