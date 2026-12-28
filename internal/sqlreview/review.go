// Package sqlreview describes a sequence of disposable SQL sessions and
// independently observed postconditions. No archive-supplied shell hooks.
package sqlreview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	ID        = "pgworkbench-review-v1"
	InputFile = "review-input.json"
	Path      = "artifacts/review.json"
	MaxInput  = 256 << 10
	maxValue  = 4096
)

type Input struct {
	Question     string `json:"question"`
	Limits       string `json:"limits"`
	Steps        []Step `json:"steps"`
	TrialBinding string `json:"trial_binding,omitempty"`
}

// Each SQL session ends before the check. Expected is literal text, never
// evaluated by PostgreSQL or inferred from the change under test.
type Step struct {
	Name         string  `json:"name"`
	SQL          string  `json:"sql"`
	Check        string  `json:"check"`
	Expected     string  `json:"expected"`
	Source       *Source `json:"source,omitempty"`
	ExpectedRows *int64  `json:"expected_rows,omitempty"`

	ProbeSQL    string `json:"probe_sql,omitempty"`
	ExpectLock  string `json:"expect_lock,omitempty"`
	MeasureCost bool   `json:"measure_cost,omitempty"`
}

type Result struct {
	Input       Input                   `json:"input"`
	Actual      []string                `json:"actual"`
	CommandTags map[string]string       `json:"command_tags,omitempty"`
	Locks       map[string]LockEvidence `json:"locks,omitempty"`
	Costs       map[string]CostEvidence `json:"costs,omitempty"`
	Conditions  *Conditions             `json:"conditions,omitempty"`
}

// Conditions deliberately omits the generated experiment spec, which changes
// even on a repeat of the same SQL. Only handoff trials record these checks.
type Conditions struct {
	Setup    string `json:"setup_digest"`
	Settings string `json:"settings_digest"`
}

func printable(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func validSQL(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 32<<10 && utf8.ValidString(s) &&
		!strings.ContainsAny(s, "\\\x00") && strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsPrint(r) && r != '\n' && r != '\t'
	}) < 0
}

func (in Input) Validate() error {
	if in.TrialBinding != "" && !evidence.IsDigest(in.TrialBinding) {
		return fmt.Errorf("invalid trial binding")
	}
	if !printable(in.Question, 512) || strings.TrimSpace(in.Question) == "" || !printable(in.Limits, 1024) || strings.TrimSpace(in.Limits) == "" {
		return fmt.Errorf("provide the review question and limits as single lines")
	}
	if len(in.Steps) < 1 || len(in.Steps) > 32 {
		return fmt.Errorf("expected 1 to 32 review steps")
	}
	seen := map[string]bool{}
	files := map[string]string{}
	var cost, hold bool
	for i, s := range in.Steps {
		if !printable(s.Name, 120) || strings.TrimSpace(s.Name) == "" || seen[s.Name] {
			return fmt.Errorf("step %d needs a unique name", i+1)
		}
		seen[s.Name] = true
		if !validSQL(s.SQL) {
			return fmt.Errorf("step %d needs SQL without psql commands or backslashes", i+1)
		}
		if s.ExpectedRows != nil && (*s.ExpectedRows < 0 || operation(s.SQL) == "") {
			return fmt.Errorf("step %d: expected_rows needs a nonnegative count and one plain UPDATE or DELETE without RETURNING", i+1)
		}
		if s.MeasureCost {
			cost = true
			if s.ExpectedRows == nil {
				return fmt.Errorf("step %d: measure_cost requires expected_rows on one UPDATE or DELETE", i+1)
			}
		}
		if s.ProbeSQL != "" || s.ExpectLock != "" {
			hold = true
			if (s.ExpectLock != "blocked" && s.ExpectLock != "independent") || !validSQL(s.ProbeSQL) || operation(s.ProbeSQL) != "UPDATE" || operation(s.SQL) != "UPDATE" || s.ExpectedRows == nil || *s.ExpectedRows != 1 {
				return fmt.Errorf("step %d: lock probe needs two plain UPDATE statements, expected_rows 1 and expect_lock blocked or independent", i+1)
			}
		}
		if src := s.Source; src != nil {
			if !validSource(src.File) || src.Digest != evidence.DigestBytes([]byte(s.SQL)) {
				return fmt.Errorf("step %d: invalid SQL source or digest", i+1)
			}
			if previous, ok := files[src.File]; ok && previous != s.SQL {
				return fmt.Errorf("inconsistent snapshots for %s", src.File)
			}
			files[src.File] = s.SQL
		}
		if !validSQL(s.Check) || !strings.HasPrefix(strings.ToUpper(s.Check), "SELECT ") || strings.Contains(s.Check, ";") {
			return fmt.Errorf("step %d needs a scalar SELECT without semicolons", i+1)
		}
		if !printable(s.Expected, maxValue) || s.Expected == "" {
			return fmt.Errorf("step %d needs explicit nonempty expected text", i+1)
		}
	}
	if cost && hold {
		return fmt.Errorf("measure_cost and controlled lock holds require separate reviews")
	}
	data, err := json.Marshal(in)
	if err != nil || len(data) > MaxInput {
		return fmt.Errorf("encoded review exceeds %d bytes", MaxInput)
	}
	return nil
}

func ReadInput(path string) (Input, error) {
	var in Input
	if err := strictjson.LoadFile(path, MaxInput, &in); err != nil {
		return Input{}, err
	}
	return in, in.Validate()
}

func (in Input) Spec() []byte {
	data, _ := json.Marshal(in)
	return []byte(`EXPERIMENT_NAME="SQL change review"
EXPERIMENT_TOPOLOGY=single
EXPERIMENT_PG_CONFIG=default
EXPERIMENT_PROFILE=smoke
EXPERIMENT_PROFILE_SIZE=small
EXPERIMENT_PROFILE_SETUP=1
EXPERIMENT_PROFILE_RUN=0
EXPERIMENT_METRICS=0
EXPERIMENT_SNAPSHOT=0
EXPERIMENT_TRUSTED_SHELL=1
EXPERIMENT_ASSERT_SHELL='"$PGWORKBENCH_BIN" __review_probe ` + evidence.DigestBytes(data) + "'\n")
}

// Matches refuses incomplete evidence even if all available values match.
func (r Result) Matches() (bool, error) {
	if err := r.Input.Validate(); err != nil {
		return false, err
	}
	if c := r.Conditions; c != nil && (r.Input.TrialBinding == "" || !evidence.IsDigest(c.Setup) || !evidence.IsDigest(c.Settings)) {
		return false, fmt.Errorf("invalid review conditions")
	}
	if len(r.Actual) != len(r.Input.Steps) {
		return false, fmt.Errorf("need one observation per step")
	}
	match := true
	counted := 0
	probed := 0
	for i, value := range r.Actual {
		if !printable(value, maxValue) {
			return false, fmt.Errorf("invalid observation %d", i+1)
		}
		step := r.Input.Steps[i]
		if step.ExpectLock != "" {
			probed++
			if !r.Locks[step.Name].valid() || r.CommandTags[step.Name] != "UPDATE 1" {
				return false, fmt.Errorf("step %d: missing or inconsistent lock evidence", i+1)
			}
		}
		if step.ExpectedRows != nil {
			counted++
			if _, err := step.rowCount(r.CommandTags[step.Name]); err != nil {
				return false, fmt.Errorf("step %d: %w", i+1, err)
			}
		}
		if !r.stepMatches(i) {
			match = false
		}
	}
	if counted != len(r.CommandTags) {
		return false, fmt.Errorf("unexpected command tag evidence")
	}
	if probed != len(r.Locks) {
		return false, fmt.Errorf("unexpected lock evidence")
	}
	if err := r.validateCosts(); err != nil {
		return false, err
	}
	return match, nil
}

func Load(dir string) (Result, error) {
	var r Result
	if info, err := os.Lstat(filepath.Join(dir, "artifacts")); err != nil || !info.IsDir() {
		return r, fmt.Errorf("missing review artifacts directory")
	}
	data, err := strictjson.ReadFile(filepath.Join(dir, Path), 2<<20)
	if err != nil {
		return r, err
	}
	if err := strictjson.Parse(data, &r); err != nil {
		return Result{}, err
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(data, canonical) {
		return Result{}, fmt.Errorf("noncanonical review record")
	}
	_, err = r.Matches()
	return r, err
}
