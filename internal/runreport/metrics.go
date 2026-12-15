package runreport

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/r314tive/postgres-experiment-workbench/internal/runartifact"
)

func renderRunMetrics(w io.Writer, runDir string, manifest runartifact.Env) error {
	fmt.Fprintln(w, "## Metrics")
	fmt.Fprintln(w)
	path := filepath.Join(runDir, "metrics.csv")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		switch manifest["metrics_enabled"] {
		case "0":
			fmt.Fprintln(w, "Metrics collection was disabled for this run.")
		case "1":
			fmt.Fprintln(w, "Metrics collection was enabled, but `metrics.csv` is missing.")
		default:
			fmt.Fprintln(w, "`metrics.csv` is missing. The collection setting is unknown.")
		}
		fmt.Fprintln(w)
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("metrics.csv is not a regular file")
	}
	if manifest["metrics_enabled"] == "0" {
		fmt.Fprintln(w, "The manifest disables metrics collection, but `metrics.csv` is present.")
		fmt.Fprintln(w)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	stats, count, problem, err := readRunMetrics(file)
	if err != nil {
		return err
	}
	if problem != "" {
		fmt.Fprintf(w, "Invalid `metrics.csv`: %s.\n\n", problem)
		return nil
	}
	if count == 0 {
		fmt.Fprintln(w, "`metrics.csv` contains a header but no samples.")
		fmt.Fprintln(w)
		return nil
	}
	fmt.Fprintf(w, "Samples: `%d`\n\n", count)
	if expected, err := strconv.Atoi(manifest["metrics_samples"]); err == nil && expected > 0 && expected != count && manifest["metrics_enabled"] == "1" {
		fmt.Fprintf(w, "The manifest requested `%d` samples.\n\n", expected)
	}
	fmt.Fprintln(w, "| Metric | First | Last | Delta | Min | Max |")
	fmt.Fprintln(w, "| --- | ---: | ---: | ---: | ---: | ---: |")
	for _, metric := range reportMetrics {
		stat, ok := stats[metric]
		if !ok {
			continue
		}
		fmt.Fprintf(w, "| `%s` | `%s` | `%s` | `%s` | `%s` | `%s` |\n", metric,
			runartifact.FormatMetric(stat.First), runartifact.FormatMetric(stat.Last),
			runartifact.FormatMetric(stat.Last-stat.First), runartifact.FormatMetric(stat.Min),
			runartifact.FormatMetric(stat.Max))
	}
	fmt.Fprintln(w)
	return nil
}

// Count CSV records, not just numeric WAL values. Read all displayed columns
// together so a malformed sample cannot silently shorten a counter's delta.
func readRunMetrics(r io.Reader) (stats map[string]runartifact.MetricStats, count int, problem string, err error) {
	reader := csv.NewReader(r)
	header, err := reader.Read()
	if err == io.EOF {
		return nil, 0, "empty file", nil
	}
	if err != nil {
		return nil, 0, "", fmt.Errorf("invalid metrics.csv header: %w", err)
	}
	var columns []int
	stats = make(map[string]runartifact.MetricStats)
	for i, name := range header {
		if slices.Contains(reportMetrics, name) {
			if _, duplicate := stats[name]; duplicate {
				return nil, 0, "duplicate column " + name, nil
			}
			columns = append(columns, i)
			stats[name] = runartifact.MetricStats{}
		}
	}
	for {
		var row []string
		row, err = reader.Read()
		if err == io.EOF {
			return stats, count, "", nil
		}
		if err != nil {
			break
		}
		if len(columns) == 0 {
			return nil, 0, "no recognized metric columns", nil
		}
		for _, i := range columns {
			name := header[i]
			value, parseErr := strconv.ParseFloat(row[i], 64)
			if parseErr != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				return nil, 0, fmt.Sprintf("invalid %s in sample %d", name, count+1), nil
			}
			stat := stats[name]
			if count == 0 {
				stat.First, stat.Min, stat.Max = value, value, value
			}
			stat.Last = value
			stat.Min, stat.Max = min(stat.Min, value), max(stat.Max, value)
			stats[name] = stat
		}
		count++
	}
	var invalid *csv.ParseError
	if errors.As(err, &invalid) {
		return nil, 0, fmt.Sprintf("malformed CSV at line %d", invalid.Line), nil
	}
	return nil, 0, "", err
}
