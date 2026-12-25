package sqlreview

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

// Offsets are measured by one monotonic clock per review, never by
// subtracting timestamps from different machines or sessions.
type CostEvidence struct {
	Step      int       `json:"step"`
	SQLDigest string    `json:"sql_digest"`
	Tag       string    `json:"tag"`
	Before    walSample `json:"before"`
	Sent      int64     `json:"sent_ns"`
	Received  int64     `json:"received_ns"`
	After     walSample `json:"after"`
	ElapsedNS int64     `json:"elapsed_ns"`
	WALBytes  uint64    `json:"wal_bytes"`
}

type walSample struct {
	System      string `json:"system_id"`
	Version     string `json:"version"`
	Started     int64  `json:"postmaster_us"`
	Timeline    string `json:"timeline"`
	Reset       int64  `json:"stats_reset_us"`
	Observer    int    `json:"observer_pid"`
	Writer      int    `json:"writer_pid"`
	OtherActive int    `json:"other_active"`
	LSN         string `json:"insert_lsn"`
}

func (s walSample) position() (uint64, error) {
	id, e1 := strconv.ParseUint(s.System, 10, 64)
	v, e2 := strconv.Atoi(s.Version)
	t, e3 := strconv.ParseUint(s.Timeline, 16, 32)
	h, l, _ := strings.Cut(s.LSN, "/")
	hi, e4 := strconv.ParseUint(h, 16, 32)
	lo, e5 := strconv.ParseUint(l, 16, 32)
	if e1 != nil || id == 0 || strconv.FormatUint(id, 10) != s.System ||
		e2 != nil || v < 140000 || strconv.Itoa(v) != s.Version ||
		e3 != nil || t == 0 || fmt.Sprintf("%08X", t) != s.Timeline ||
		e4 != nil || e5 != nil || hi|lo == 0 || fmt.Sprintf("%X/%X", hi, lo) != s.LSN ||
		s.Started <= 0 || s.Reset <= 0 || s.Observer <= 0 || s.Writer <= 0 || s.Writer == s.Observer || s.OtherActive < 0 {
		return 0, fmt.Errorf("invalid WAL sample")
	}
	return hi<<32 | lo, nil
}

func (s walSample) compatible(b walSample) bool {
	return s.System == b.System && s.Version == b.Version && s.Started == b.Started && s.Timeline == b.Timeline && s.Reset == b.Reset
}

func (c CostEvidence) delta() (uint64, error) {
	a, b := c.Before, c.After
	start, err := a.position()
	if err != nil {
		return 0, err
	}
	end, err := b.position()
	if err != nil {
		return 0, err
	}
	if !a.compatible(b) || a.Writer != b.Writer || a.Observer != b.Observer || end < start ||
		c.Sent <= 0 || c.Received <= c.Sent || c.Received-c.Sent > int64(costTimeout) {
		return 0, fmt.Errorf("incompatible WAL or timing endpoints")
	}
	return end - start, nil
}

// CheckCostRun binds the fresh postmaster to the enclosing run. Manifest
// timestamps are second-resolution; elapsed never uses this wall clock.
func (r Result) CheckCostRun(version, started, finished string) error {
	if len(r.Costs) == 0 {
		return nil
	}
	begin, err1 := time.Parse(time.RFC3339, started)
	end, err2 := time.Parse(time.RFC3339, finished)
	for _, c := range r.Costs {
		if err1 != nil || err2 != nil || c.Before.Version != version || c.Before.Started < begin.UnixMicro() || c.Before.Started >= end.Add(time.Second).UnixMicro() {
			return fmt.Errorf("cost server outside recorded run or version mismatch")
		}
	}
	return nil
}

func (r Result) validateCosts() error {
	var prev CostEvidence
	count := 0
	for i, s := range r.Input.Steps {
		if !s.MeasureCost {
			continue
		}
		count++
		c := r.Costs[s.Name]
		if c.Step != i+1 || c.SQLDigest != evidence.DigestBytes([]byte(s.SQL)) || c.Tag != r.CommandTags[s.Name] {
			return fmt.Errorf("step %d: missing or mismatched cost evidence", i+1)
		}
		if wal, err := c.delta(); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		} else if c.WALBytes != wal || c.ElapsedNS != c.Received-c.Sent {
			return fmt.Errorf("step %d: cost differs from endpoints", i+1)
		}
		if count > 1 {
			last, _ := prev.After.position()
			next, _ := c.Before.position()
			if !c.Before.compatible(prev.After) || next < last || c.Sent <= prev.Received {
				return fmt.Errorf("step %d: incompatible cost windows", i+1)
			}
		}
		prev = c
	}
	if count != len(r.Costs) {
		return fmt.Errorf("unexpected cost evidence")
	}
	return nil
}

// The observer stays privileged. The writer never needs monitoring rights.
// Require an idle writer outside a transaction on both sides of the DML.
const sampleSQL = `SELECT json_build_object(
 'system_id',(pg_control_system()).system_identifier::text,
 'version',current_setting('server_version_num'),
 'postmaster_us',(extract(epoch FROM pg_postmaster_start_time())*1000000)::bigint,
 'timeline',left(pg_walfile_name(pg_current_wal_insert_lsn()),8),
 'stats_reset_us',(extract(epoch FROM stats_reset)*1000000)::bigint,
 'observer_pid',pg_backend_pid(),'writer_pid',w.pid,
 'other_active',(SELECT count(*) FROM pg_stat_activity WHERE pid NOT IN (pg_backend_pid(),w.pid) AND state='active'),
 'insert_lsn',pg_current_wal_insert_lsn()::text)
 FROM pg_stat_wal LEFT JOIN pg_stat_activity w ON w.pid=%d AND w.state='idle' AND w.xact_start IS NULL;`

const costTimeout = 25 * time.Second

func runCost(root, guard, start string, s Step, index int, origin time.Time) (CostEvidence, error) {
	var c CostEvidence
	ctx, cancel := context.WithTimeout(context.Background(), costTimeout)
	defer cancel()
	writer, err := openClient(ctx, root, guard+start)
	if err != nil {
		return c, err
	}
	defer writer.close()
	observer, err := openClient(ctx, root, guard)
	if err != nil {
		return c, err
	}
	defer observer.close()
	sample := func(dst *walSample) error {
		line, err := observer.ask(fmt.Sprintf(sampleSQL, writer.pid))
		if err != nil {
			return err
		}
		if err := strictjson.Parse([]byte(line), dst); err != nil {
			return err
		}
		if dst.Observer != observer.pid || dst.Writer != writer.pid {
			return fmt.Errorf("unexpected cost sessions")
		}
		_, err = dst.position()
		return err
	}
	c.Step = index + 1
	c.SQLDigest = evidence.DigestBytes([]byte(s.SQL))
	sql := "\\unset QUIET\n" + s.SQL
	if !strings.HasSuffix(strings.TrimSpace(s.SQL), ";") {
		sql += "\n;"
	}
	if err := sample(&c.Before); err != nil {
		return c, err
	}
	c.Sent = time.Since(origin).Nanoseconds()
	c.Tag, err = writer.ask(sql)
	c.Received = time.Since(origin).Nanoseconds()
	if err != nil {
		return c, err
	}
	// A tag may arrive before the backend publishes idle. Synchronize via
	// a read-only round trip before the closing snapshot.
	if line, err := writer.ask("\\set QUIET 1\nSELECT 1;"); err != nil || line != "1" {
		return c, fmt.Errorf("writer synchronization failed")
	}
	if err := sample(&c.After); err != nil {
		return c, err
	}
	c.WALBytes, err = c.delta()
	c.ElapsedNS = c.Received - c.Sent
	return c, err
}
