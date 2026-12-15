package runartifact

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"math/big"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/metricsplan"
)

// Metrics describes an ordinary run. Benchmark protocols have their own
// phase coverage, reset and cadence rules and do not use these deltas.
type Metrics struct {
	Stats                     map[string]MetricStats
	Count                     int
	First, Last               time.Time
	TimeVerified, HasIdentity bool
}

// Keep the float fields for callers of the original statistical API. The
// display methods use the exact decimal samples, never a float subtraction.
type MetricStats struct {
	First, Last, Min, Max, Delta     float64
	Count                            int
	Valid, DeltaValid, ResetVerified bool
	DeltaIssue                       string
	first, last, min, max, delta     string
}

func (s MetricStats) FirstText() string { return s.first }
func (s MetricStats) LastText() string  { return s.last }
func (s MetricStats) MinText() string   { return s.min }
func (s MetricStats) MaxText() string   { return s.max }
func (s MetricStats) DeltaText() string {
	if !s.DeltaValid {
		return "n/a"
	}
	return s.delta
}

// MetricsError distinguishes malformed input from a failed read.
type MetricsError struct{ problem string }

func (e *MetricsError) Error() string { return e.problem }
func invalidMetrics(format string, args ...any) error {
	return &MetricsError{fmt.Sprintf(format, args...)}
}

var (
	utcStamp    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?Z$`)
	lsn         = regexp.MustCompile(`^[0-9A-F]{1,8}/[0-9A-F]{1,8}$`)
	placeholder = regexp.MustCompile(`^t(0|[1-9][0-9]*)?$`)
)

func parseTimestamp(value string) (time.Time, bool) {
	stamp, err := time.Parse(time.RFC3339Nano, value)
	return stamp, err == nil && !stamp.IsZero() && utcStamp.MatchString(value)
}

// PostgreSQL emits unsigned decimal integers, including numeric wal_bytes.
// Compare their canonical text without rounding or allocating per counter.
func validSample(name, value string) bool {
	if value == "" || len(value) > 38 || len(value) > 1 && value[0] == '0' {
		return false
	}
	if name == "wal_bytes" {
		for i := range value {
			if value[i] < '0' || value[i] > '9' {
				return false
			}
		}
		return true
	}
	_, err := strconv.ParseUint(value, 10, 64)
	return err == nil
}

func less(a, b string) bool {
	return len(a) < len(b) || len(a) == len(b) && a < b
}

func (s *MetricStats) observe(value string, gauge bool) {
	if s.Count == 0 {
		s.first, s.min, s.max = value, value, value
	} else if !gauge && less(value, s.last) && s.DeltaIssue == "" {
		s.DeltaIssue = "counter decreased"
	}
	if less(value, s.min) {
		s.min = value
	}
	if less(s.max, value) {
		s.max = value
	}
	s.Count++
	s.last = value
}

func (s *MetricStats) finish(gauge, resetKnown bool, issue string) {
	s.Valid = s.Count != 0
	if !s.Valid {
		return
	}
	s.First, _ = strconv.ParseFloat(s.first, 64)
	s.Last, _ = strconv.ParseFloat(s.last, 64)
	s.Min, _ = strconv.ParseFloat(s.min, 64)
	s.Max, _ = strconv.ParseFloat(s.max, 64)
	switch {
	case gauge:
		s.DeltaIssue = "gauge"
	case s.Count < 2:
		s.DeltaIssue = "only one sample"
	case issue != "":
		s.DeltaIssue = issue
	case s.DeltaIssue == "":
		end, _ := new(big.Int).SetString(s.last, 10)
		start, _ := new(big.Int).SetString(s.first, 10)
		s.delta = end.Sub(end, start).String()
		s.Delta, _ = strconv.ParseFloat(s.delta, 64)
		s.DeltaValid, s.ResetVerified = true, resetKnown
	}
}

type metricColumn struct {
	name     string
	position int
	gauge    bool
	stats    MetricStats
}

type sampler struct {
	data                     Metrics
	columns                  []metricColumn
	index                    map[string]int
	database, oid            string
	start, dbReset, walReset time.Time
	dbIssue, walIssue        string
	legacyTime               string
}

func (s *sampler) header(fields []string) error {
	s.index = make(map[string]int, len(fields))
	for i, name := range fields {
		if _, seen := s.index[name]; seen {
			return invalidMetrics("duplicate column %s", name)
		}
		s.index[name] = i
		gauge := slices.Contains(GaugeMetrics, name)
		if gauge || slices.Contains(CumulativeMetrics, name) {
			s.columns = append(s.columns, metricColumn{name: name, position: i, gauge: gauge})
		}
	}
	if _, ok := s.index["sampled_at"]; !ok {
		return invalidMetrics("missing sampled_at column")
	}
	s.data.HasIdentity = slices.Equal(fields, metricsplan.ContextHeader)
	if !s.data.HasIdentity && len(s.columns) != 0 {
		for _, name := range fields {
			if !slices.Contains(metricsplan.Header, name) {
				return invalidMetrics("unexpected or incomplete metrics header")
			}
		}
	}
	return nil
}

func (s *sampler) timestamp(value string) error {
	stamp, ok := parseTimestamp(value)
	if !ok && !s.data.HasIdentity && len(s.index) < len(metricsplan.Header) && placeholder.MatchString(value) {
		// Old compact fixture files use t or numbered labels instead of UTC.
		if s.data.TimeVerified || s.legacyTime != "" && (s.legacyTime == "t") != (value == "t") {
			return invalidMetrics("mixed UTC timestamps and sample labels")
		}
		if s.legacyTime != "" && value != "t" && !less(s.legacyTime, value) {
			return invalidMetrics("sampled_at values are not monotonic")
		}
		s.legacyTime = value
		return nil
	}
	if !ok || s.legacyTime != "" {
		return invalidMetrics("row %d sampled_at is not UTC RFC3339", s.data.Count+2)
	}
	if s.data.Count == 0 {
		s.data.First = stamp
	} else if !stamp.After(s.data.Last) {
		return invalidMetrics("sampled_at values are not monotonic")
	}
	s.data.Last, s.data.TimeVerified = stamp, true
	return nil
}

func (s *sampler) identity(row []string) error {
	first := s.data.Count == 0
	if i, ok := s.index["database_name"]; ok {
		name := row[i]
		if name == "" || len(name) > 63 || !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			return invalidMetrics("invalid database_name in sample %d", s.data.Count+1)
		}
		if !first && name != s.database {
			s.dbIssue, s.walIssue = "database changed", "database changed"
		}
		s.database = name
	}
	if i, ok := s.index["current_wal_lsn"]; ok && !lsn.MatchString(row[i]) {
		return invalidMetrics("invalid current_wal_lsn in sample %d", s.data.Count+1)
	}
	if !s.data.HasIdentity {
		return nil
	}
	oid := row[s.index["database_oid"]]
	if _, err := strconv.ParseUint(oid, 10, 32); err != nil || oid[0] == '0' {
		return invalidMetrics("invalid database_oid in sample %d", s.data.Count+1)
	}
	if !first && oid != s.oid {
		s.dbIssue, s.walIssue = "database_oid changed", "database_oid changed"
	}
	s.oid = oid
	for _, field := range []struct {
		name     string
		previous *time.Time
		issue    *string
	}{
		{"database_stats_reset", &s.dbReset, &s.dbIssue},
		{"wal_stats_reset", &s.walReset, &s.walIssue},
		{"postmaster_started_at", &s.start, nil},
	} {
		text := row[s.index[field.name]]
		var stamp time.Time
		if text != "" || field.issue == nil {
			var ok bool
			if stamp, ok = parseTimestamp(text); !ok || stamp.After(s.data.Last) {
				return invalidMetrics("invalid %s in sample %d", field.name, s.data.Count+1)
			}
		}
		if !first && !stamp.Equal(*field.previous) {
			if field.issue == nil {
				s.dbIssue, s.walIssue = "postmaster restarted", "postmaster restarted"
			} else if *field.issue == "" {
				*field.issue = field.name + " changed"
			}
		}
		*field.previous = stamp
	}
	return nil
}

func (s *sampler) sample(row []string) error {
	if len(s.columns) == 0 {
		return invalidMetrics("no recognized metric columns")
	}
	if err := s.timestamp(row[s.index["sampled_at"]]); err != nil {
		return err
	}
	if err := s.identity(row); err != nil {
		return err
	}
	for i := range s.columns {
		col := &s.columns[i]
		value := row[col.position]
		if !validSample(col.name, value) {
			return invalidMetrics("invalid %s in sample %d", col.name, s.data.Count+1)
		}
		col.stats.observe(value, col.gauge)
	}
	s.data.Count++
	return nil
}

// ReadMetrics consumes the CSV once. The sampler emits a single physical
// line per record; no supported field can contain CR or LF. Bound records
// before encoding/csv allocates storage for an unclosed quoted field.
func ReadMetrics(r io.Reader) (Metrics, error) {
	var s sampler
	source := bufio.NewScanner(r)
	for line := 1; source.Scan(); line++ {
		record := source.Text()
		fields := strings.Split(record, ",")
		if strings.ContainsRune(record, '"') {
			var err error
			fields, err = csv.NewReader(strings.NewReader(record)).Read()
			if err != nil {
				return Metrics{}, invalidMetrics("malformed CSV at line %d", line)
			}
		}
		if line == 1 {
			if err := s.header(fields); err != nil {
				return Metrics{}, err
			}
			continue
		}
		if len(fields) != len(s.index) {
			return Metrics{}, invalidMetrics("malformed CSV at line %d", line)
		}
		if err := s.sample(fields); err != nil {
			return Metrics{}, err
		}
	}
	if err := source.Err(); err != nil {
		return Metrics{}, err
	}
	if s.index == nil {
		return Metrics{}, invalidMetrics("empty file")
	}
	s.data.Stats = make(map[string]MetricStats, len(s.columns))
	for _, col := range s.columns {
		// Two NULL reset values are compatible, but they are not positive
		// evidence of a stable reset timestamp for that counter scope.
		issue, reset := s.dbIssue, s.dbReset
		if strings.HasPrefix(col.name, "wal_") {
			issue, reset = s.walIssue, s.walReset
		}
		col.stats.finish(col.gauge, !reset.IsZero(), issue)
		s.data.Stats[col.name] = col.stats
	}
	return s.data, nil
}

func ReadMetricsFile(path string) (Metrics, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Metrics{}, err
	}
	if !info.Mode().IsRegular() {
		return Metrics{}, fmt.Errorf("metrics.csv is not a regular file")
	}
	if info.Size() > 16<<30 {
		return Metrics{}, invalidMetrics("file exceeds 16 GiB")
	}
	f, err := openMetrics(path)
	if err != nil {
		return Metrics{}, err
	}
	defer f.Close()
	same := func(current os.FileInfo, err error) bool {
		return err == nil && os.SameFile(info, current) && current.Mode() == info.Mode() &&
			current.Size() == info.Size() && current.ModTime().Equal(info.ModTime())
	}
	if !same(f.Stat()) {
		return Metrics{}, fmt.Errorf("metrics.csv changed while opening")
	}
	input := &io.LimitedReader{R: f, N: info.Size() + 1}
	data, err := ReadMetrics(input)
	if err != nil {
		return Metrics{}, err
	}
	if input.N != 1 || !same(f.Stat()) || !same(os.Lstat(path)) {
		return Metrics{}, fmt.Errorf("metrics.csv changed while reading")
	}
	return data, nil
}
