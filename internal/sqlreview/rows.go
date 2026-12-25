package sqlreview

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var dmlStart = regexp.MustCompile(`(?i)^(UPDATE|DELETE)[[:space:]]`)
var returning = regexp.MustCompile(`(?i)\bRETURNING\b`)

// Deliberately narrow: no second statement, psql variables or result rows
// that could be mistaken for a completion tag. PostgreSQL parses the SQL.
func operation(sql string) string {
	sql = strings.TrimSuffix(strings.TrimSpace(sql), ";")
	m := dmlStart.FindStringSubmatch(sql)
	if m == nil || strings.ContainsAny(sql, ";:") || returning.MatchString(sql) {
		return ""
	}
	return strings.ToUpper(m[1])
}

func (s Step) rowCount(tag string) (int64, error) {
	op, n, ok := strings.Cut(tag, " ")
	rows, err := strconv.ParseInt(n, 10, 64)
	if !ok || op != operation(s.SQL) || err != nil || rows < 0 || strconv.FormatInt(rows, 10) != n {
		return 0, fmt.Errorf("missing or invalid PostgreSQL command tag")
	}
	return rows, nil
}

// Called only after validating observations and tags.
func (r Result) stepMatches(i int) bool {
	s := r.Input.Steps[i]
	if s.ExpectLock != "" && s.ExpectLock != r.Locks[s.Name].Outcome {
		return false
	}
	if s.Expected != r.Actual[i] {
		return false
	}
	if s.ExpectedRows == nil {
		return true
	}
	rows, err := s.rowCount(r.CommandTags[s.Name])
	return err == nil && rows == *s.ExpectedRows
}
