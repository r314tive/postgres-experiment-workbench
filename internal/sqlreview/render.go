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
	if c := r.Conditions; c != nil {
		fmt.Fprintf(&b, "\nSetup files: %s\n\nInitial session settings: %s\n", c.Setup, c.Settings)
	}
	block(r.Input.Question)
	if len(r.Locks) > 0 {
		b.WriteString("Controlled transaction hold, not production wait time. Source: artifacts/review.json, locks by step name.\n\n")
	}
	if len(r.Costs) > 0 {
		b.WriteString("Cost: monotonic client elapsed from sending one statement to its completion tag (includes psql, commit and any waits; lock wait not measured separately). WAL: cluster-wide pg_current_wal_insert_lsn() difference around that exchange, including a synchronization SELECT and possible background writes. Other active sessions are endpoint counts only. No controlled hold, per-statement WAL attribution or production estimate. Source: artifacts/review.json, costs by step name.\n\n")
	}
	detail := func(i int) string {
		s := r.Input.Steps[i]
		text := fmt.Sprintf("%s\nExpected: %q\nObserved: %q", s.Name, s.Expected, r.Actual[i])
		if s.MeasureCost {
			c := r.Costs[s.Name]
			wal, _ := c.delta()
			text += fmt.Sprintf("\nCost observed: elapsed %d ns; WAL %d bytes (%s -> %s); other active sessions %d -> %d", c.Received-c.Sent, wal, c.Before.LSN, c.After.LSN, c.Before.OtherActive, c.After.OtherActive)
		} else if len(r.Costs) > 0 {
			text += "\nCost: not requested"
		}
		if s.ExpectLock != "" {
			l := r.Locks[s.Name]
			text += fmt.Sprintf("\nLock expected: %s; observed: %s\nObserver %d: pg_blocking_pids(%d) = %s; holder PID %d\n%s; probe %s, rolled back", s.ExpectLock, l.Outcome, l.Observer, l.Probe, l.Blockers, l.Holder, l.Order, l.ProbeTag)
		}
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
		if s.ExpectLock != "" {
			b.WriteString("Competing session (rolled back):\n")
			block(s.ProbeSQL)
			b.WriteString("Postcondition in a new session:\n")
		}
		block(s.Check)
	}
	_, err = io.WriteString(w, b.String())
	return err
}
