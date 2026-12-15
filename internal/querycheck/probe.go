package querycheck

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const InputFile = "query-input.json"
const partialFailure = "after first setting, no comparison: "

// Probe is an assertion hook inside an exported, supervised single-server run.
// Validate the actual server before any setup, not just the loopback address.
func Probe(root, digest string) error {
	dir := filepath.Join(root, "runs", "query")
	for k, v := range map[string]string{
		"PGWORKBENCH_SUPERVISED": "1", "PGWORKBENCH_EXACT_ENVIRONMENT": "1", "PGWORKBENCH_EXPERIMENT_MODE": "1",
		"PGWORKBENCH_RUNTIME": "native", "POSTGRES_HOST": "127.0.0.1", "POSTGRES_DB": "pg_experiment_workbench",
		"POSTGRES_USER": "postgres", "EXPERIMENT_SPEC_ID": ID, "RUN_DIR": dir, "REPO_DIR": root,
	} {
		if os.Getenv(k) != v {
			return fmt.Errorf("query requires isolated native runtime (%s)", k)
		}
	}
	data, err := strictjson.ReadFile(filepath.Join(root, InputFile), 512<<10)
	if err != nil {
		return err
	}
	var in Input
	if err = strictjson.Parse(data, &in); err != nil {
		return err
	}
	if err = in.validate(); err != nil {
		return err
	}
	if evidence.DigestBytes(data) != digest || evidence.DigestBytes(in.Spec()) != os.Getenv("EXPERIMENT_SPEC_SHA256") {
		return fmt.Errorf("query input does not match the execution spec")
	}
	wait := exec.Command(filepath.Join(root, "scripts", "native_runtime.sh"), "wait", "single")
	wait.Dir = root
	wait.Stderr = os.Stderr
	if err := wait.Run(); err != nil {
		return fmt.Errorf("cannot verify managed query server: %w", err)
	}

	observed, err := execute(root, in)
	r := Result{Input: in, Observations: observed}
	if err != nil {
		r.Failure = "execution error: " + err.Error()
	} else {
		r.Failure = r.mismatch()
	}
	data, err = json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > maxResult {
		return fmt.Errorf("query evidence too large")
	}
	f, err := os.OpenFile(filepath.Join(dir, Path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := r.validate(); err != nil {
		return err
	}
	if r.Failure != "" {
		return fmt.Errorf("query check failed; see %s", Path)
	}
	return nil
}

type limitedBuffer struct {
	buf      bytes.Buffer // Do not promote ReadFrom: io.Copy must always use Write.
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n > b.limit-b.buf.Len() {
		b.exceeded = true
		p = p[:b.limit-b.buf.Len()]
	}
	b.buf.Write(p)
	return n, nil
}

func execute(root string, in Input) ([]Observation, error) {
	cmd := exec.Command(filepath.Join(root, "scripts", "psql.sh"), "-w", "-qAt")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(program(root, in))
	out, stderr := &limitedBuffer{limit: 2 << 20}, &limitedBuffer{limit: 8192}
	cmd.Stdout = out
	cmd.Stderr = stderr
	runErr := cmd.Run()
	if runErr != nil {
		message, _, _ := strings.Cut(strings.TrimSpace(stderr.buf.String()), "\n")
		if message == "" {
			message = runErr.Error()
		}
		// psql emits a complete JSON line per successful setting. Preserve
		// only a validated first observation, never a partial line or a pair
		// from a failed transaction.
		if !out.exceeded && len(in.WorkMemKB) == 2 && bytes.HasSuffix(out.buf.Bytes(), []byte("\n")) {
			var first Observation
			if err := strictjson.ParseAllowNull(out.buf.Bytes(), &first); err == nil &&
				first.WorkMemKB == in.WorkMemKB[0] && validatePlan(first.Plan, first.WorkMemKB) == nil {
				return []Observation{first}, fmt.Errorf("%s%s", partialFailure, message)
			}
		}
		return nil, fmt.Errorf("%s", message)
	}
	if out.exceeded {
		return nil, fmt.Errorf("query output exceeds 2 MiB")
	}
	var rows []Observation
	for _, line := range bytes.Split(bytes.TrimSpace(out.buf.Bytes()), []byte("\n")) {
		var row Observation
		if err := strictjson.ParseAllowNull(line, &row); err != nil {
			return nil, fmt.Errorf("unexpected probe output: %w", err)
		}
		rows = append(rows, row)
	}
	result := Result{Input: in, Observations: rows}
	result.Failure = result.mismatch()
	if err := result.validate(); err != nil {
		return nil, err
	}
	return rows, nil
}

func program(root string, in Input) string {
	var sql strings.Builder
	// Check the physical data directory on the same connection used for DDL.
	fmt.Fprintf(&sql, `SELECT current_setting('data_directory') = convert_from(decode('%s','hex'),'UTF8') AS owned \gset
\if :owned
\else
 SELECT 1/0;
\endif
CREATE ROLE query_reader NOLOGIN;
GRANT USAGE ON SCHEMA smoke TO query_reader;
GRANT SELECT ON smoke.items TO query_reader;
CREATE FUNCTION public.query_probe(q text, kb int) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER AS $body$
DECLARE
    answer text;
    plan json;
    stage text := 'value';
BEGIN
    -- The scalar subquery requires one column, INTO STRICT one row. Cast
    -- before JSON encoding to distinguish jsonb '"1"' from jsonb '1'.
    EXECUTE 'SELECT (SELECT requested.*)::text FROM (' || q || E'\n) AS requested' INTO STRICT answer;
    IF answer IS NULL THEN RAISE EXCEPTION 'expected a non-NULL value'; END IF;
    stage := 'EXPLAIN ANALYZE';
    EXECUTE 'EXPLAIN (ANALYZE, BUFFERS, WAL, SETTINGS, TIMING OFF, FORMAT JSON) ' || q INTO plan;
    IF (SELECT setting::int FROM pg_settings WHERE name='work_mem') <> kb THEN
        RAISE EXCEPTION 'work_mem changed during query';
    END IF;
    RETURN jsonb_build_object('value', answer, 'work_mem_kb', kb, 'plan', plan);
EXCEPTION WHEN OTHERS THEN
    RAISE EXCEPTION 'work_mem=%%kB (%%): %%', kb, stage, SQLERRM USING ERRCODE = SQLSTATE;
END
$body$;
SET statement_timeout = '10s';
SET temp_file_limit = '128MB';
SET SESSION AUTHORIZATION query_reader;
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL max_parallel_workers_per_gather = 0;
SET LOCAL jit = off;
`, hex.EncodeToString([]byte(filepath.Join(root, ".tmp", "native", "single", "data"))))
	encoded := hex.EncodeToString([]byte(strings.TrimSuffix(in.SQL, ";")))
	for _, kb := range in.WorkMemKB {
		fmt.Fprintf(&sql, "SET LOCAL work_mem = '%dkB';\nSELECT public.query_probe(convert_from(decode('%s','hex'),'UTF8'),%d);\n", kb, encoded, kb)
	}
	sql.WriteString("ROLLBACK;\n")
	return sql.String()
}
