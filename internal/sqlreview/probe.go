package sqlreview

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

func Probe(root, digest string) error {
	dir := filepath.Join(root, "runs", "review")
	for key, want := range map[string]string{
		"PGWORKBENCH_SUPERVISED": "1", "PGWORKBENCH_EXACT_ENVIRONMENT": "1", "PGWORKBENCH_EXPERIMENT_MODE": "1",
		"PGWORKBENCH_RUNTIME": "native", "POSTGRES_HOST": "127.0.0.1", "POSTGRES_DB": "pg_experiment_workbench",
		"POSTGRES_USER": "postgres", "EXPERIMENT_SPEC_ID": ID, "RUN_DIR": dir, "REPO_DIR": root,
	} {
		if os.Getenv(key) != want {
			return fmt.Errorf("review requires isolated native runtime (%s)", key)
		}
	}
	in, err := ReadInput(filepath.Join(root, InputFile))
	if err != nil {
		return err
	}
	data, _ := json.Marshal(in)
	if evidence.DigestBytes(data) != digest || evidence.DigestBytes(in.Spec()) != os.Getenv("EXPERIMENT_SPEC_SHA256") {
		return fmt.Errorf("review differs from execution spec")
	}
	wait := exec.Command(filepath.Join(root, "scripts", "native_runtime.sh"), "wait", "single")
	wait.Dir = root
	wait.Stderr = os.Stderr
	if err := wait.Run(); err != nil {
		return fmt.Errorf("cannot verify managed review server: %w", err)
	}
	r, err := execute(root, in)
	if err != nil {
		return err
	}
	match, err := r.Matches()
	if err != nil {
		return err
	}
	data, err = json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, Path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if !match {
		return fmt.Errorf("review postcondition mismatch; see %s", Path)
	}
	return nil
}

func execute(root string, in Input) (Result, error) {
	// Check ownership on every new connection. Only trusted, reviewed SQL:
	// the role limits accidental changes, not malicious input.
	guard := fmt.Sprintf(`SELECT current_setting('data_directory') = convert_from(decode('%s','hex'),'UTF8') AS owned \gset
\if :owned
\else
 SELECT 1/0;
\endif
SET statement_timeout = '15s';
SET temp_file_limit = '128MB';
`, hex.EncodeToString([]byte(filepath.Join(root, ".tmp", "native", "single", "data"))))
	session := func(sql string, out io.Writer) error {
		cmd := exec.Command(filepath.Join(root, "scripts", "psql.sh"), "-w", "-qAt")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(guard + sql + "\n")
		cmd.Stdout = out
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	const start = "SET SESSION AUTHORIZATION reviewer; SET search_path = review, pg_catalog;\n"
	r := Result{Input: in, CommandTags: make(map[string]string)}
	setup := "CREATE ROLE reviewer NOLOGIN; CREATE SCHEMA review AUTHORIZATION reviewer;\n"
	var obs boundedOutput
	if in.TrialBinding != "" {
		setup += start + settingsSQL
	}
	if err := session(setup, &obs); err != nil {
		return Result{}, err
	}
	if in.TrialBinding != "" {
		c, err := reviewConditions(root, obs.buf.Bytes())
		if err != nil {
			return Result{}, err
		}
		r.Conditions = &c
	}
	origin := time.Now()
	for i, s := range in.Steps {
		sqlText := start + s.SQL
		var completion boundedOutput
		var output io.Writer = io.Discard
		if s.ExpectedRows != nil {
			// Leave setup quiet. Capture only the top-level completion tag.
			sqlText = start + "\\unset QUIET\n" + s.SQL
			output = &completion
		}
		if s.MeasureCost {
			cost, err := runCost(root, guard, start, s, i, origin)
			if err != nil {
				return Result{}, fmt.Errorf("step %d: cost unavailable: %w", i+1, err)
			}
			if r.Costs == nil {
				r.Costs = make(map[string]CostEvidence)
			}
			r.Costs[s.Name] = cost
			completion.buf.WriteString(cost.Tag + "\n")
		} else if s.ExpectLock != "" {
			lock, err := runLock(root, guard, start, s)
			if err != nil {
				return Result{}, fmt.Errorf("step %d: lock observation unavailable: %w", i+1, err)
			}
			if r.Locks == nil {
				r.Locks = make(map[string]LockEvidence)
			}
			r.Locks[s.Name] = lock
			completion.buf.WriteString(lock.HolderTag + "\n")
		} else if err := session(sqlText, output); err != nil {
			return Result{}, fmt.Errorf("step %d SQL failed: %w", i+1, err)
		}
		if s.ExpectedRows != nil {
			tag, complete := strings.CutSuffix(completion.buf.String(), "\n")
			if _, err := s.rowCount(tag); !complete || err != nil {
				return Result{}, fmt.Errorf("step %d: expected one PostgreSQL command tag", i+1)
			}
			r.CommandTags[s.Name] = tag
		}
		// A scalar subquery rejects multiple columns or rows. Zero rows and
		// SQL NULL both produce null, which strictjson rejects.
		sql := start + "BEGIN READ ONLY; SELECT pg_catalog.to_json((\n" + s.Check + "\n)::text); ROLLBACK;"
		var out boundedOutput
		if err := session(sql, &out); err != nil {
			return Result{}, fmt.Errorf("step %d check failed: %w", i+1, err)
		}
		var value string
		if err := strictjson.Parse(out.buf.Bytes(), &value); err != nil {
			return Result{}, fmt.Errorf("step %d needs one non-null value: %w", i+1, err)
		}
		r.Actual = append(r.Actual, value)
	}
	return r, nil
}

// Sample the review role before the seed, not the environment of the
// reporting process. No session values or host paths leave the probe.
const settingsSQL = `SELECT pg_catalog.json_build_array(
    current_setting('DateStyle'), current_setting('TimeZone'),
    current_setting('IntervalStyle'), current_setting('standard_conforming_strings'),
    current_setting('server_encoding'), current_setting('client_encoding'),
    datcollate, datctype)
  FROM pg_catalog.pg_database WHERE datname = current_database();`

func reviewConditions(root string, observed []byte) (Conditions, error) {
	var settings []string
	if err := strictjson.Parse(observed, &settings); err != nil || len(settings) != 8 {
		return Conditions{}, fmt.Errorf("missing review session settings")
	}
	for _, s := range settings {
		if s == "" {
			return Conditions{}, fmt.Errorf("empty review session setting")
		}
	}
	files := map[string]string{}
	for _, path := range []string{".env.example", "configs/default/postgresql.conf", "topologies/single.env",
		"profiles/smoke/profile.env", "profiles/smoke/sql/00_setup.sql"} {
		digest, err := evidence.DigestFile(filepath.Join(root, path))
		if err != nil {
			return Conditions{}, fmt.Errorf("review setup: %w", err)
		}
		files[path] = digest
	}
	setup, _ := json.Marshal(files)
	session, _ := json.Marshal(settings)
	return Conditions{Setup: evidence.DigestBytes(setup), Settings: evidence.DigestBytes(session)}, nil
}

type boundedOutput struct{ buf bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 8*maxValue {
		return 0, fmt.Errorf("review output too large")
	}
	return b.buf.Write(p)
}
