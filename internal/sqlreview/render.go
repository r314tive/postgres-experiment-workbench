package sqlreview

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Indented blocks keep author text and captured data out of Markdown markup.
func Render(w io.Writer, r Result, status, serverVersion string) error {
	match, err := r.Matches()
	if err != nil {
		return err
	}
	if status != "failed" && status != "passed" || status == "passed" && !match {
		return fmt.Errorf("inconsistent review status")
	}
	var b strings.Builder
	block := func(s string) { fmt.Fprintf(&b, "\n    %s\n\n", strings.ReplaceAll(s, "\n", "\n    ")) }
	fmt.Fprintf(&b, "## SQL review: %s\n", status)
	if n, err := strconv.Atoi(serverVersion); err == nil && n >= 100000 {
		fmt.Fprintf(&b, "\nPostgreSQL %d.%d · disposable native cluster\n", n/10000, n%10000)
	}
	block(r.Input.Question)
	detail := func(i int) string {
		s := r.Input.Steps[i]
		text := fmt.Sprintf("%s\nExpected: %q\nObserved: %q", s.Name, s.Expected, r.Actual[i])
		if s.ExpectedRows != nil {
			tag := r.CommandTags[s.Name]
			rows, _ := s.rowCount(tag)
			text += fmt.Sprintf("\nRows expected: %d; observed: %d (PostgreSQL: %s)", *s.ExpectedRows, rows, tag)
		}
		return text
	}
	if len(r.CommandTags) > 0 {
		b.WriteString("Affected rows: PostgreSQL completion tags in artifacts/review.json, command_tags by step name. Not physical I/O or proof of commit.\n\n")
	}
	for i := range r.Input.Steps {
		if !r.stepMatches(i) {
			fmt.Fprintf(&b, "First mismatch at step %d. Later steps ran on the resulting state.\n", i+1)
			block(detail(i))
			break
		}
	}
	if match && status == "failed" {
		b.WriteString("Checks matched but the run failed outside these checks.\n\n")
	}
	b.WriteString("Recorded postconditions only. Not a production approval. Author's limits:\n")
	block(r.Input.Limits)
	for i, s := range r.Input.Steps {
		label := "match"
		if !r.stepMatches(i) {
			label = "MISMATCH"
		}
		fmt.Fprintf(&b, "### Step %d: %s\n", i+1, label)
		block(detail(i))
		fmt.Fprintf(&b, "Source: artifacts/review.json · input.steps[%d], actual[%d]. SQL session, then separate read-only check:\n", i, i)
		if s.Source != nil {
			block(s.Source.File + "\n" + s.Source.Digest)
		}
		block(s.SQL)
		block(s.Check)
	}
	_, err = io.WriteString(w, b.String())
	return err
}
