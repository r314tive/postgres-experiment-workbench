package sqlreview

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	beforeRelease = "probe completed before holder release"
	afterRelease  = "holder blocked probe; completion confirmed after release"
)

type LockEvidence struct {
	Holder     int    `json:"holder_pid"`
	Probe      int    `json:"probe_pid"`
	Observer   int    `json:"observer_pid"`
	Blockers   string `json:"blockers"`
	ProbeState string `json:"probe_state"`
	WaitType   string `json:"wait_event_type"`
	Outcome    string `json:"outcome"`
	Order      string `json:"order"`
	HolderTag  string `json:"holder_tag"`
	ProbeTag   string `json:"probe_tag"`
	Commit     string `json:"holder_end"`
	Rollback   string `json:"probe_end"`
}

func (l LockEvidence) valid() bool {
	if l.Holder <= 0 || l.Probe <= 0 || l.Observer <= 0 || l.Holder == l.Probe || l.Observer == l.Holder || l.Observer == l.Probe || l.HolderTag != "UPDATE 1" || l.ProbeTag != "UPDATE 1" || l.Commit != "COMMIT" || l.Rollback != "ROLLBACK" {
		return false
	}
	switch l.Outcome {
	case "blocked":
		return l.ProbeState == "active" && l.WaitType == "Lock" && l.Blockers == fmt.Sprintf("{%d}", l.Holder) && l.Order == afterRelease
	case "independent":
		return l.ProbeState == "idle in transaction" && (l.WaitType == "Client" || l.WaitType == "") && l.Blockers == "{}" && l.Order == beforeRelease
	}
	return false
}

type client struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *bufio.Scanner
	pid    int
}

func openClient(ctx context.Context, root, setup string) (*client, error) {
	cmd := exec.CommandContext(ctx, filepath.Join(root, "scripts", "psql.sh"), "-w", "-qAt")
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	c := &client{cmd: cmd, input: in, output: bufio.NewScanner(out)}
	line, err := c.ask(setup + "SELECT pg_catalog.pg_backend_pid();")
	if err == nil {
		c.pid, err = strconv.Atoi(line)
	}
	if err != nil || c.pid <= 0 {
		c.close()
		return nil, fmt.Errorf("cannot identify review session: %v", err)
	}
	return c, nil
}

func (c *client) close() {
	c.input.Close()
	// On any incomplete schedule, disconnect to abort the open transaction.
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
}

func (c *client) read() (string, error) {
	if !c.output.Scan() {
		return "", fmt.Errorf("session %d ended before response", c.pid)
	}
	return c.output.Text(), nil
}
func (c *client) ask(sql string) (string, error) {
	if _, err := fmt.Fprintln(c.input, sql); err != nil {
		return "", err
	}
	return c.read()
}

func updateSQL(sql string) string {
	return "\\unset QUIET\n" + strings.TrimSuffix(strings.TrimSpace(sql), ";") + "\n;"
}

func runLock(root, guard, start string, s Step) (LockEvidence, error) {
	var l LockEvidence
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	setup := guard + start + "SET statement_timeout='5s'; SET idle_in_transaction_session_timeout='10s'; BEGIN;\n"
	holder, err := openClient(ctx, root, setup)
	if err != nil {
		return l, err
	}
	defer holder.close()
	probe, err := openClient(ctx, root, setup)
	if err != nil {
		return l, err
	}
	defer probe.close()
	observer, err := openClient(ctx, root, guard)
	if err != nil {
		return l, err
	}
	defer observer.close()
	l.Holder, l.Probe, l.Observer = holder.pid, probe.pid, observer.pid
	l.HolderTag, err = holder.ask(updateSQL(s.SQL))
	if err != nil || l.HolderTag != "UPDATE 1" {
		return l, fmt.Errorf("expected holder UPDATE 1, got %q: %v", l.HolderTag, err)
	}
	if _, err = fmt.Fprintln(probe.input, updateSQL(s.ProbeSQL)); err != nil {
		return l, err
	}

	// The probe might still be idle after its PID query. Only accept an idle
	// transaction after the UPDATE itself, never absence of an edge alone.
	query := fmt.Sprintf(`SELECT coalesce((
 SELECT CASE WHEN p.pid IS NULL OR h.pid IS NULL THEN 'gone'
 WHEN h.state='idle in transaction' AND p.query ~* '^[[:space:]]*update[[:space:]]'
 THEN p.state || '|' || pg_blocking_pids(p.pid)::text || '|' || coalesce(p.wait_event_type,'') END
 FROM (SELECT 1) anchor
 LEFT JOIN pg_stat_activity p ON p.pid=%d
 LEFT JOIN pg_stat_activity h ON h.pid=%d
),'pending');`, l.Probe, l.Holder)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		state, err := observer.ask(query)
		if err != nil {
			return l, err
		}
		if state == "gone" {
			return l, fmt.Errorf("writer disconnected before lock observation")
		}
		parts := strings.Split(state, "|")
		if len(parts) == 3 {
			l.ProbeState, l.WaitType = parts[0], parts[2]
			if parts[0] == "active" && parts[1] == fmt.Sprintf("{%d}", l.Holder) && parts[2] == "Lock" {
				l.Outcome, l.Order, l.Blockers = "blocked", afterRelease, parts[1]
				break
			}
			if parts[0] == "idle in transaction" && parts[1] == "{}" && (parts[2] == "Client" || parts[2] == "") {
				l.ProbeTag, err = probe.read()
				if err != nil {
					return l, err
				}
				l.Outcome, l.Order, l.Blockers = "independent", beforeRelease, parts[1]
				break
			}
		}
		select {
		case <-ctx.Done():
			return l, ctx.Err()
		case <-tick.C:
		}
	}
	l.Commit, err = holder.ask("COMMIT;")
	if err != nil || l.Commit != "COMMIT" {
		return l, fmt.Errorf("holder commit not confirmed")
	}
	if l.Outcome == "blocked" {
		l.ProbeTag, err = probe.read()
		if err != nil {
			return l, err
		}
	}
	l.Rollback, err = probe.ask("ROLLBACK;")
	if err != nil || !l.valid() {
		return l, fmt.Errorf("expected one probe row and confirmed rollback, got %q and %q", l.ProbeTag, l.Rollback)
	}
	return l, nil
}
