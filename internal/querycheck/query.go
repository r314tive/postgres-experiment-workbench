// Package querycheck defines the SQL check carried by a standard experiment run.
package querycheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	ID        = "pgworkbench-query-v1"
	Path      = "artifacts/query.json"
	MaxSQL    = 32 << 10
	maxResult = 8 << 20
)

type Input struct {
	SQL       string  `json:"sql"`
	Expected  *string `json:"expected,omitempty"`
	WorkMemKB []int   `json:"work_mem_kb"`
}

type Observation struct {
	Value     string          `json:"value"`
	WorkMemKB int             `json:"work_mem_kb"`
	Plan      json.RawMessage `json:"plan"`
}

type Result struct {
	Input        Input         `json:"input"`
	Observations []Observation `json:"observations"`
	Failure      string        `json:"failure"`
}

var memory = regexp.MustCompile(`(?i)^([1-9][0-9]{0,4})(kb|mb)$`)
var selectStart = regexp.MustCompile(`(?i)^(select|with)[[:space:]]`)

func New(sql string, expected *string, workMem string) (Input, error) {
	in := Input{SQL: strings.TrimSpace(sql), Expected: expected}
	for _, part := range strings.Split(workMem, ",") {
		m := memory.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			return Input{}, fmt.Errorf("work-mem: expected 64kB to 64MB, e.g. 64kB,16MB")
		}
		kb, _ := strconv.Atoi(m[1])
		if strings.EqualFold(m[2], "MB") {
			kb *= 1024
		}
		in.WorkMemKB = append(in.WorkMemKB, kb)
	}
	return in, in.validate()
}

func (in Input) validate() error {
	// Narrow input contract, not an SQL sandbox. PostgreSQL enforces privileges
	// and a read-only transaction. User text never reaches psql's command parser.
	if len(in.SQL) > MaxSQL || !utf8.ValidString(in.SQL) || !selectStart.MatchString(in.SQL) ||
		strings.ContainsAny(strings.TrimSuffix(in.SQL, ";"), ";\\\x00") {
		return fmt.Errorf("provide one UTF-8 SELECT or WITH query (up to 32 KiB, no embedded semicolons or backslashes)")
	}
	if in.Expected != nil && (len(*in.Expected) > MaxSQL || !utf8.ValidString(*in.Expected) || strings.ContainsRune(*in.Expected, 0)) {
		return fmt.Errorf("expected value must be UTF-8 text up to 32 KiB without NUL")
	}
	if len(in.WorkMemKB) < 1 || len(in.WorkMemKB) > 2 {
		return fmt.Errorf("choose one or two work-mem values")
	}
	for i, kb := range in.WorkMemKB {
		if kb < 64 || kb > 65536 || i > 0 && kb == in.WorkMemKB[0] {
			return fmt.Errorf("work-mem must be distinct and between 64kB and 64MB")
		}
	}
	return nil
}

// Spec binds the exact input to experiment_spec_digest. The hook receives
// only a digest, never SQL or user-supplied shell syntax.
func (in Input) Spec() []byte {
	data, _ := json.Marshal(in)
	return []byte(`EXPERIMENT_NAME="SQL check"
EXPERIMENT_TOPOLOGY=single
EXPERIMENT_PG_CONFIG=default
EXPERIMENT_PROFILE=smoke
EXPERIMENT_PROFILE_SIZE=small
EXPERIMENT_PROFILE_SETUP=1
EXPERIMENT_PROFILE_RUN=0
EXPERIMENT_METRICS=0
EXPERIMENT_SNAPSHOT=0
EXPERIMENT_TRUSTED_SHELL=1
EXPERIMENT_ASSERT_SHELL='"$PGWORKBENCH_BIN" __query_probe ` + evidence.DigestBytes(data) + "'\n")
}

func (r Result) mismatch() string {
	for i, o := range r.Observations {
		if r.Input.Expected != nil && *r.Input.Expected != o.Value {
			return fmt.Sprintf("unexpected result at %dkB", o.WorkMemKB)
		}
		if i > 0 && r.Observations[0].Value != o.Value {
			return "results differ across work_mem settings"
		}
	}
	return ""
}

func (r Result) validate() error {
	if err := r.Input.validate(); err != nil {
		return err
	}
	prefix := "execution error: "
	if len(r.Observations) > 0 {
		prefix += partialFailure
	}
	partial := len(r.Observations) < len(r.Input.WorkMemKB) &&
		strings.HasPrefix(r.Failure, prefix) && len(r.Failure) > len(prefix)
	if !partial && len(r.Observations) != len(r.Input.WorkMemKB) {
		return fmt.Errorf("observation count does not match work_mem settings")
	}
	for i, o := range r.Observations {
		if o.WorkMemKB != r.Input.WorkMemKB[i] {
			return fmt.Errorf("observation %d has unexpected work_mem", i+1)
		}
		if err := validatePlan(o.Plan, o.WorkMemKB); err != nil {
			return fmt.Errorf("observation %d: %w", i+1, err)
		}
	}
	if !partial && r.mismatch() != r.Failure {
		return fmt.Errorf("query outcome disagrees with observed values")
	}
	return nil
}

// Load reads exactly the canonical record written by the probe. Missing or
// null value fields must never quietly become a successful empty string.
func Load(dir string) (Result, error) {
	var r Result
	info, err := os.Lstat(filepath.Join(dir, "artifacts"))
	if err != nil {
		return r, err
	}
	if !info.IsDir() {
		return r, fmt.Errorf("artifacts must be a real directory")
	}
	data, err := strictjson.ReadFile(filepath.Join(dir, Path), maxResult)
	if err != nil {
		return r, err
	}
	if err = strictjson.ParseAllowNull(data, &r); err != nil {
		return r, err
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(data, canonical) {
		return r, fmt.Errorf("noncanonical query record")
	}
	return r, r.validate()
}
