package sqlreview

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pathguard"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

type Source struct {
	File   string `json:"file"`
	Digest string `json:"digest"`
}

func validSource(name string) bool {
	return fs.ValidPath(name) && printable(name, 1024) && strings.HasSuffix(name, ".sql") && !strings.ContainsAny(name, "\\:") && !strings.HasPrefix(name, ".") && !strings.Contains(name, "/.")
}

// ReadScenario accepts author input only. Stored source metadata is never
// accepted as an instruction to read a file, even during offline comparison.
func ReadScenario(path string) (Input, error) {
	data, err := strictjson.ReadFile(path, MaxInput)
	if err != nil {
		return Input{}, err
	}
	return ParseScenario(data, filepath.Dir(path))
}

// ParseScenario resolves sql_file relative to the declaring document.
func ParseScenario(data []byte, base string) (Input, error) {
	var doc struct {
		Question string `json:"question"`
		Limits   string `json:"limits"`
		Steps    []struct {
			Name         string  `json:"name"`
			SQL          *string `json:"sql"`
			File         *string `json:"sql_file"`
			Check        string  `json:"check"`
			Expected     string  `json:"expected"`
			ExpectedRows *int64  `json:"expected_rows,omitempty"`

			ProbeSQL    string `json:"probe_sql,omitempty"`
			ExpectLock  string `json:"expect_lock,omitempty"`
			MeasureCost bool   `json:"measure_cost,omitempty"`
		} `json:"steps"`
	}
	if len(data) > MaxInput {
		return Input{}, fmt.Errorf("scenario exceeds %d bytes", MaxInput)
	}
	if err := strictjson.Parse(data, &doc); err != nil {
		return Input{}, err
	}
	// encoding/json accepts case aliases (sql_file and SQL_FILE) and
	// silently takes the last one. Check exact keys before opening any SQL.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Input{}, err
	}
	for k := range fields {
		switch k {
		case "question", "limits", "steps":
		default:
			return Input{}, fmt.Errorf("unknown review key %q", k)
		}
	}
	var steps []map[string]json.RawMessage
	if err := json.Unmarshal(fields["steps"], &steps); err != nil {
		return Input{}, err
	}
	for i, step := range steps {
		if step["probe_sql"] != nil || step["expect_lock"] != nil {
			if doc.Steps[i].ProbeSQL == "" || doc.Steps[i].ExpectLock == "" {
				return Input{}, fmt.Errorf("step %d: specify both probe_sql and expect_lock", i+1)
			}
		}
		for k := range step {
			switch k {
			case "sql", "sql_file", "name", "check", "expected", "expected_rows", "probe_sql", "expect_lock", "measure_cost":
			default:
				return Input{}, fmt.Errorf("step %d: unknown key %q", i+1, k)
			}
		}
	}
	if len(doc.Steps) > 32 {
		return Input{}, fmt.Errorf("too many steps")
	}
	in := Input{Question: doc.Question, Limits: doc.Limits}
	cache := map[string]string{}
	var root *os.File
	for i, s := range doc.Steps {
		step := Step{Name: s.Name, Check: s.Check, Expected: s.Expected, ExpectedRows: s.ExpectedRows, ProbeSQL: s.ProbeSQL, ExpectLock: s.ExpectLock}
		step.MeasureCost = s.MeasureCost
		if (s.SQL == nil) == (s.File == nil) {
			return Input{}, fmt.Errorf("step %d: specify exactly one of sql or sql_file", i+1)
		}
		if s.SQL != nil {
			step.SQL = *s.SQL
		} else {
			name := *s.File
			if !validSource(name) {
				return Input{}, fmt.Errorf("step %d: expected a relative .sql path", i+1)
			}
			if root == nil {
				var err error
				root, err = os.Open(base)
				if err != nil {
					return Input{}, err
				}
				defer root.Close()
			}
			sql, ok := cache[name]
			if !ok {
				f, err := pathguard.OpenInputAt(root, name)
				if err != nil {
					return Input{}, fmt.Errorf("%s: %w", name, err)
				}
				data, err := strictjson.ReadOpenedFile(f, 32<<10)
				f.Close()
				if err != nil {
					return Input{}, fmt.Errorf("%s: %w", name, err)
				}
				sql = string(data)
				cache[name] = sql
			}
			step.SQL = sql
			step.Source = &Source{File: name, Digest: evidence.DigestBytes([]byte(sql))}
		}
		in.Steps = append(in.Steps, step)
	}
	return in, in.Validate()
}

// Compare the local declaration too: removing a step, switching filenames
// or weakening an expectation must not produce a match.
func (in Input) CompareSources(path string) error {
	hasFiles := false
	for _, s := range in.Steps {
		if s.Source != nil {
			hasFiles = true
			break
		}
	}
	if !hasFiles {
		return fmt.Errorf("inline review: no file provenance to compare")
	}
	local, err := ReadScenario(path)
	if err != nil {
		return err
	}
	if len(local.Steps) != len(in.Steps) {
		return fmt.Errorf("step count changed")
	}
	for i, s := range in.Steps {
		if !reflect.DeepEqual(s, local.Steps[i]) {
			if s.Source != nil {
				return fmt.Errorf("step %d (%s): SQL or declaration changed", i+1, s.Source.File)
			}
			return fmt.Errorf("step %d changed", i+1)
		}
	}
	if local.Question != in.Question || local.Limits != in.Limits {
		return fmt.Errorf("review question or limits changed")
	}
	return nil
}
