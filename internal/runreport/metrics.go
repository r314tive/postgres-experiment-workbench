package runreport

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
)

const scopeNote = "WAL covers the whole cluster. Database counters include other sessions. Activity and lock samples include the sampler itself."
const legacyNote = "No reset context: counter differences are descriptive only. A reset between samples cannot be ruled out."

func metricNotes(m runartifact.Metrics) []string {
	if m.Count == 0 {
		return []string{"No usable samples."}
	}
	var notes []string
	if m.TimeVerified {
		notes = append(notes, fmt.Sprintf("Observed window: %s to %s (%s).", m.First.Format(time.RFC3339Nano), m.Last.Format(time.RFC3339Nano), m.Last.Sub(m.First)))
	} else {
		notes = append(notes, "Sample labels are not UTC timestamps; elapsed time is unknown.")
	}
	if !m.HasIdentity {
		notes = append(notes, legacyNote)
	}
	if m.Count == 1 {
		return append(notes, "Only one sample: a counter delta needs at least two samples.")
	}
	// Keep output deterministic even when several counters share one boundary.
	var reasons []string
	affected := make(map[string][]string)
	for _, name := range runartifact.CumulativeMetrics {
		stat, ok := m.Stats[name]
		if !ok || stat.DeltaIssue == "" {
			continue
		}
		if _, ok := affected[stat.DeltaIssue]; !ok {
			reasons = append(reasons, stat.DeltaIssue)
		}
		affected[stat.DeltaIssue] = append(affected[stat.DeltaIssue], name)
	}
	var unknown []string
	for _, metric := range []struct{ name, scope string }{{"xact_commit", "database"}, {"wal_bytes", "WAL"}} {
		if stat := m.Stats[metric.name]; m.HasIdentity && stat.DeltaValid && !stat.ResetVerified {
			unknown = append(unknown, metric.scope)
		}
	}
	if len(unknown) != 0 {
		notes = append(notes, "No reset timestamp for "+strings.Join(unknown, " or ")+". Those counter differences are descriptive only.")
	} else if m.HasIdentity && len(reasons) == 0 {
		notes = append(notes, "Database identity, server start and reset markers were stable across the recorded samples.")
	}
	for _, reason := range reasons {
		notes = append(notes, fmt.Sprintf("Delta unavailable (%s): %s.", reason, strings.Join(affected[reason], ", ")))
	}
	return notes
}

func renderRunMetrics(w io.Writer, runDir string, manifest runartifact.Env) error {
	fmt.Fprintln(w, "## Metrics")
	fmt.Fprintln(w)
	path := filepath.Join(runDir, "metrics.csv")
	if manifest["metrics_enabled"] == "0" {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			fmt.Fprintln(w, "Metrics collection was disabled for this run.")
		} else if err != nil {
			return err
		} else {
			fmt.Fprintln(w, "The manifest disables metrics collection, but `metrics.csv` is present. Its values were not used.")
		}
		fmt.Fprintln(w)
		return nil
	}
	m, err := runartifact.ReadMetricsFile(path)
	var invalid *runartifact.MetricsError
	switch {
	case os.IsNotExist(err):
		if manifest["metrics_enabled"] == "1" {
			fmt.Fprintln(w, "Metrics collection was enabled, but `metrics.csv` is missing.")
		} else {
			fmt.Fprintln(w, "`metrics.csv` is missing. The collection setting is unknown.")
		}
		fmt.Fprintln(w)
		return nil
	case errors.As(err, &invalid):
		fmt.Fprintf(w, "Invalid `metrics.csv`: %s.\n\n", invalid)
		return nil
	case err != nil:
		return err
	case manifest["source_spec_kind"] == "benchmark" && m.HasIdentity:
		fmt.Fprintln(w, "Invalid `metrics.csv`: benchmark requires the stable 25-column sampler header.")
		fmt.Fprintln(w)
		return nil
	case m.Count == 0:
		fmt.Fprintln(w, "`metrics.csv` contains a header but no samples.")
		fmt.Fprintln(w)
		return nil
	}
	fmt.Fprintf(w, "Samples: `%d`\n\n", m.Count)
	if expected, err := strconv.Atoi(manifest["metrics_samples"]); err == nil && expected > 0 && expected != m.Count {
		fmt.Fprintf(w, "The manifest requested `%d` samples. The series is incomplete or inconsistent; no deltas are shown.\n\n", expected)
		return nil
	}
	for _, line := range metricNotes(m) {
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w, scopeNote)
	fmt.Fprintln(w)
	for _, group := range []struct {
		title string
		names []string
		gauge bool
	}{
		{"Cumulative counters", runartifact.CumulativeMetrics, false},
		{"Gauges at sample times", runartifact.GaugeMetrics, true},
	} {
		if !slices.ContainsFunc(group.names, func(name string) bool { return m.Stats[name].Valid }) {
			continue
		}
		fmt.Fprintf(w, "### %s\n\n", group.title)
		if group.gauge {
			fmt.Fprintln(w, "| Metric | First | Last | Min | Max |")
			fmt.Fprintln(w, "| --- | ---: | ---: | ---: | ---: |")
		} else {
			fmt.Fprintln(w, "| Metric | First | Last | Delta | Min | Max |")
			fmt.Fprintln(w, "| --- | ---: | ---: | ---: | ---: | ---: |")
		}
		for _, metric := range group.names {
			stat, ok := m.Stats[metric]
			if !ok {
				continue
			}
			fmt.Fprintf(w, "| `%s` | `%s` | `%s` |", metric, stat.FirstText(), stat.LastText())
			if !group.gauge {
				fmt.Fprintf(w, " `%s` |", stat.DeltaText())
			}
			fmt.Fprintf(w, " `%s` | `%s` |\n", stat.MinText(), stat.MaxText())
		}
		fmt.Fprintln(w)
	}
	return nil
}
