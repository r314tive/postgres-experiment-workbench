package warmup

import (
	"fmt"
	"strings"
	"time"
)

const (
	beforeWarmup     = "before_warmup"
	afterWarmup      = "after_warmup"
	afterMeasurement = "after_measurement"
)

// Checkpoint pairs the observed state with transactional, cumulative counters.
// The end of warmup doubles as the gate before a separate measurement.
type Checkpoint struct {
	Phase     string   `json:"phase"`
	ElapsedNS int64    `json:"elapsed_ns"`
	Digest    string   `json:"digest"`
	Snapshot  Snapshot `json:"snapshot"`
	Writes    int64    `json:"writes"`
	DDL       int64    `json:"ddl"`
	GuardOK   bool     `json:"guard_ok"`
}

// Only the checkpoints are stored. Status and changes are derived on replay.
type Dataset struct {
	Status      string       `json:"status"`
	Checkpoints []Checkpoint `json:"checkpoints"`
	Changes     []string     `json:"changes,omitempty"`
}

func (c Checkpoint) changes(seed Snapshot) []string {
	var changes []string
	if c.Phase == beforeWarmup {
		if err := c.Snapshot.CheckSeed(); err != nil {
			changes = append(changes, err.Error())
		}
	} else {
		changes = seed.Changes(c.Snapshot)
	}
	if !c.GuardOK {
		changes = append(changes, "dataset guard unavailable")
	}
	if c.Writes == 1 {
		changes = append(changes, "1 committed write statement")
	} else if c.Writes > 1 {
		changes = append(changes, fmt.Sprintf("%d committed write statements", c.Writes))
	}
	if c.DDL == 1 {
		changes = append(changes, "1 committed DDL command")
	} else if c.DDL > 1 {
		changes = append(changes, fmt.Sprintf("%d committed DDL commands", c.DDL))
	}
	return changes
}

func checkJournal(points []Checkpoint, status string, trace *Trace) (*Dataset, error) {
	phases := [...]string{beforeWarmup, afterWarmup, afterMeasurement}
	if points == nil || len(points) > len(phases) {
		return nil, fmt.Errorf("missing or oversized dataset journal")
	}
	d := &Dataset{Status: "unchanged", Checkpoints: points}
	if status == Failed {
		if trace != nil {
			return nil, fmt.Errorf("failed warmup must not publish a trace")
		}
		d.Status = "incomplete"
	} else if trace == nil || (status != Stable && status != Inconclusive) ||
		(status == Stable && len(points) != 3) || (status == Inconclusive && len(points) != 2) {
		return nil, fmt.Errorf("dataset checkpoints disagree with warmup outcome")
	}
	for i, c := range points {
		if c.Phase != phases[i] || c.ElapsedNS <= 0 || c.ElapsedNS > int64(3*time.Minute) ||
			(i > 0 && c.ElapsedNS <= points[i-1].ElapsedNS) || c.Writes < 0 || c.DDL < 0 {
			return nil, fmt.Errorf("invalid dataset checkpoint %d", i+1)
		}
		if err := c.Snapshot.Validate(); err != nil {
			return nil, err
		}
		if c.Snapshot.Digest() != c.Digest {
			return nil, fmt.Errorf("dataset digest mismatch at %s", c.Phase)
		}
		if changes := c.changes(points[0].Snapshot); len(changes) != 0 {
			if status != Failed || i != len(points)-1 {
				return nil, fmt.Errorf("dataset changed at %s: %s", c.Phase, strings.Join(changes, ", "))
			}
			d.Status, d.Changes = "changed", changes
		}
	}
	// Replay has already bounded the number and duration of the probes.
	if trace != nil {
		var ns int64
		for _, elapsed := range trace.WarmupNS {
			ns += elapsed
		}
		if points[1].ElapsedNS-points[0].ElapsedNS < ns ||
			(status == Stable && points[2].ElapsedNS-points[1].ElapsedNS < trace.MeasurementNS) {
			return nil, fmt.Errorf("pgbench elapsed time exceeds dataset checkpoint interval")
		}
	}
	return d, nil
}
