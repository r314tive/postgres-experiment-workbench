package runartifact

import (
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
)

func MetricStat(path string, column string) (MetricStats, error) {
	m, err := ReadMetricsFile(path)
	if os.IsNotExist(err) {
		return MetricStats{}, nil
	}
	return m.Stats[column], err
}

// ReadRunMetrics respects disabled collection and declared sample counts
// when comparing or aggregating runs. Missing data has no usable statistics.
func ReadRunMetrics(dir string) (Metrics, error) {
	manifest, err := LoadOptionalEnv(filepath.Join(dir, "manifest.env"))
	if err != nil {
		return Metrics{}, err
	}
	switch manifest["metrics_enabled"] {
	case "0":
		return Metrics{}, nil
	case "", "1":
	default:
		return Metrics{}, fmt.Errorf("invalid metrics_enabled in %s", dir)
	}
	m, err := ReadMetricsFile(filepath.Join(dir, "metrics.csv"))
	if os.IsNotExist(err) {
		return Metrics{}, nil
	}
	if err != nil {
		return Metrics{}, fmt.Errorf("%s/metrics.csv: %w", dir, err)
	}
	if manifest["source_spec_kind"] == "benchmark" && m.HasIdentity {
		return Metrics{}, fmt.Errorf("%s/metrics.csv: benchmark requires the stable 25-column sampler header", dir)
	}
	if expected, err := strconv.Atoi(manifest["metrics_samples"]); err == nil && expected > 0 && m.Count != expected {
		return Metrics{}, fmt.Errorf("%s/metrics.csv: got %d samples, want %d", dir, m.Count, expected)
	}
	return m, nil
}

func RunMetricValue(runDir, metric, mode string) (float64, bool, error) {
	m, err := ReadRunMetrics(runDir)
	if err != nil {
		return 0, false, err
	}
	s := m.Stats[metric]
	switch mode {
	case "delta":
		return s.Delta, s.DeltaValid, nil
	case "max":
		return s.Max, s.Valid, nil
	default:
		return 0, false, fmt.Errorf("unsupported metric mode: %s", mode)
	}
}

type AggregateStats struct {
	Count, Unavailable, Unverified int
	Min, Avg, Max, Stddev          float64
	Valid                          bool
	min, max                       string
	average                        *big.Rat
	stddev                         *big.Float
}

func (s AggregateStats) MinText() string {
	if !s.Valid {
		return "n/a"
	}
	if s.min != "" {
		return s.min
	}
	return FormatMetricFixed(s.Min, false)
}

func (s AggregateStats) MaxText() string {
	if !s.Valid {
		return "n/a"
	}
	if s.max != "" {
		return s.max
	}
	return FormatMetricFixed(s.Max, false)
}

func (s AggregateStats) AvgText(decimals bool) string {
	if !s.Valid {
		return "n/a"
	}
	if s.average == nil {
		return FormatMetricFixed(s.Avg, decimals)
	}
	if !decimals && s.average.IsInt() {
		return s.average.Num().String()
	}
	return s.average.FloatString(3)
}

func (s AggregateStats) StddevText() string {
	if !s.Valid {
		return "n/a"
	}
	if s.stddev == nil {
		return FormatMetricFixed(s.Stddev, true)
	}
	return s.stddev.Text('f', 3)
}

func (s AggregateStats) TrendFrom(first AggregateStats) string {
	if !first.Valid || !s.Valid {
		return "n/a"
	}
	if s.average == nil || first.average == nil {
		return FormatMetricFixed(s.Avg-first.Avg, false)
	}
	diff := new(big.Rat).Sub(s.average, first.average)
	if diff.IsInt() {
		return diff.Num().String()
	}
	return diff.FloatString(3)
}

// Use integer sums through the variance subtraction. With large, nearly
// equal samples a float sum of squares can lose all the variation.
type accumulator struct {
	stats        AggregateStats
	sum, squares big.Int
}

func (a *accumulator) add(s MetricStats, mode string, verified bool) {
	if !s.Valid || mode == "delta" && !s.DeltaValid {
		a.stats.Unavailable++
		return
	}
	if !verified {
		a.stats.Unverified++
	}
	text := s.max
	if mode == "delta" {
		text = s.delta
	}
	if a.stats.Count == 0 || less(text, a.stats.min) {
		a.stats.min = text
	}
	if a.stats.Count == 0 || less(a.stats.max, text) {
		a.stats.max = text
	}
	a.stats.Count++
	value, _ := new(big.Int).SetString(text, 10)
	a.sum.Add(&a.sum, value)
	a.squares.Add(&a.squares, value.Mul(value, value))
}

func (a *accumulator) finish() AggregateStats {
	s := a.stats
	if s.Count == 0 {
		return s
	}
	n := big.NewInt(int64(s.Count))
	s.Valid = true
	s.Min, _ = strconv.ParseFloat(s.min, 64)
	s.Max, _ = strconv.ParseFloat(s.max, 64)
	s.average = new(big.Rat).SetFrac(&a.sum, n)
	s.Avg, _ = s.average.Float64()
	variance := new(big.Int).Mul(n, &a.squares)
	variance.Sub(variance, new(big.Int).Mul(&a.sum, &a.sum))
	s.stddev = new(big.Float).SetPrec(256).SetInt(variance)
	s.stddev.Sqrt(s.stddev).Quo(s.stddev, new(big.Float).SetInt(n))
	s.Stddev, _ = s.stddev.Float64()
	return s
}

func AggregateMetric(runDirs []string, metric, mode string) (AggregateStats, error) {
	if mode != "delta" && mode != "max" {
		return AggregateStats{}, fmt.Errorf("unsupported metric mode: %s", mode)
	}
	var a accumulator
	for _, dir := range runDirs {
		m, err := ReadRunMetrics(dir)
		if err != nil {
			return AggregateStats{}, err
		}
		stat := m.Stats[metric]
		a.add(stat, mode, m.TimeVerified && (mode == "max" || stat.ResetVerified))
	}
	return a.finish(), nil
}

// AggregateMetrics reads each enabled run just once. Keys are metric:delta
// for counters and metric:max for gauges, as used by the series reports.
func AggregateMetrics(runDirs []string) (map[string]AggregateStats, error) {
	counters := make([]accumulator, len(CumulativeMetrics))
	gauges := make([]accumulator, len(GaugeMetrics))
	for _, dir := range runDirs {
		m, err := ReadRunMetrics(dir)
		if err != nil {
			return nil, err
		}
		for i, name := range CumulativeMetrics {
			stat := m.Stats[name]
			counters[i].add(stat, "delta", stat.ResetVerified)
		}
		for i, name := range GaugeMetrics {
			gauges[i].add(m.Stats[name], "max", m.TimeVerified)
		}
	}
	stats := make(map[string]AggregateStats)
	for i, name := range CumulativeMetrics {
		stats[name+":delta"] = counters[i].finish()
	}
	for i, name := range GaugeMetrics {
		stats[name+":max"] = gauges[i].finish()
	}
	return stats, nil
}
