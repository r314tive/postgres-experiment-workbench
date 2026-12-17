package warmup

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

// This trigger is database-wide. It belongs exclusively to the private
// throwaway cluster. Installing it last excludes initialization itself.
const installJournal = `
CREATE SCHEMA warmup_guard;
CREATE TABLE warmup_guard.counters (writes bigint NOT NULL, ddl bigint NOT NULL);
INSERT INTO warmup_guard.counters VALUES (0,0);
CREATE FUNCTION warmup_guard.write_statement() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
 UPDATE warmup_guard.counters SET writes = writes + 1;
 RETURN NULL;
END $$;
DO $$
DECLARE
 t text;
BEGIN
 FOREACH t IN ARRAY ARRAY['pgbench_accounts','pgbench_branches','pgbench_tellers','pgbench_history'] LOOP
  EXECUTE format('CREATE TRIGGER warmup_write AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON @schema.%I
                  FOR EACH STATEMENT EXECUTE FUNCTION warmup_guard.write_statement()', t);
  EXECUTE format('ALTER TABLE @schema.%I ENABLE ALWAYS TRIGGER warmup_write', t);
 END LOOP;
END $$;
CREATE FUNCTION warmup_guard.schema_change() RETURNS event_trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
 UPDATE warmup_guard.counters SET ddl = ddl + 1;
END $$;
CREATE EVENT TRIGGER warmup_ddl ON ddl_command_end EXECUTE FUNCTION warmup_guard.schema_change();
`

// Capture counters, trigger presence and the workload snapshot at the same
// MVCC instant. A missing counter row is not equivalent to a zero counter.
// tgtype 60 is AFTER STATEMENT for INSERT | DELETE | UPDATE | TRUNCATE.
const observeJournal = `
SELECT json_build_object(
 'snapshot', (@snapshot),
 'writes', writes,
 'ddl', ddl,
 'guard_ok',
 (SELECT count(*) = 4 FROM pg_trigger t
  JOIN pg_class c ON c.oid = t.tgrelid
  WHERE c.relnamespace = '@schema'::regnamespace
    AND c.relname IN ('pgbench_accounts','pgbench_branches','pgbench_tellers','pgbench_history')
    AND t.tgname = 'warmup_write' AND t.tgenabled = 'A' AND t.tgtype = 60 AND t.tgqual IS NULL
    AND t.tgfoid = 'warmup_guard.write_statement()'::regprocedure)
 AND coalesce(current_setting('event_triggers',true), 'on') = 'on'
 AND EXISTS (SELECT FROM pg_event_trigger
   WHERE evtname = 'warmup_ddl' AND evtevent = 'ddl_command_end'
     AND evtenabled IN ('O','A') AND evttags IS NULL AND evtfoid = 'warmup_guard.schema_change()'::regprocedure)
) FROM warmup_guard.counters;
`

func (t nativeTarget) checkpoint(schema, pid, phase string, start time.Time) (Checkpoint, error) {
	snapshot := snapshotSQL(schema)
	if snapshot == "" {
		return Checkpoint{}, fmt.Errorf("invalid warmup schema")
	}
	sql := "SET LOCAL search_path = pg_catalog;\n"
	if phase == beforeWarmup {
		sql += strings.ReplaceAll(installJournal, "@schema", schema)
	} else {
		sql += "SET TRANSACTION READ ONLY;\n"
	}
	sql += strings.NewReplacer("@schema", schema, "@snapshot", snapshot).Replace(observeJournal)
	output, err := t.managedSQL(pid, sql)
	if err != nil {
		return Checkpoint{}, fmt.Errorf("dataset %s: %w", phase, err)
	}
	var row struct {
		Snapshot Snapshot `json:"snapshot"`
		Writes   int64    `json:"writes"`
		DDL      int64    `json:"ddl"`
		GuardOK  bool     `json:"guard_ok"`
	}
	if err := strictjson.ParseRequired([]byte(output), &row); err != nil {
		return Checkpoint{}, fmt.Errorf("dataset %s: %w", phase, err)
	}
	if err := row.Snapshot.Validate(); err != nil {
		return Checkpoint{}, err
	}
	return Checkpoint{
		Phase: phase, ElapsedNS: time.Since(start).Nanoseconds(),
		Snapshot: row.Snapshot, Digest: row.Snapshot.Digest(), Writes: row.Writes, DDL: row.DDL, GuardOK: row.GuardOK,
	}, nil
}

// Check the same managed postmaster in the session that executes the SQL.
// Only fixed statements and validated generated schema names enter this path.
func (t nativeTarget) managedSQL(pid, statements string) (string, error) {
	dir := filepath.Join(t.root, ".tmp", "native", "single", "data")
	lines := strings.Split(pid, "\n")
	if len(lines) < 4 || lines[1] != dir || lines[3] != t.port || !t.stillOwned(pid) {
		return "", fmt.Errorf("warmup postmaster directory, PID or port mismatch")
	}
	sql := `SELECT current_setting('data_directory') = :'data_dir'
 AND inet_server_addr() = '127.0.0.1'::inet AND inet_server_port() = :'port'::integer
 AND current_database() = 'pg_experiment_workbench' AND current_user = 'postgres'
 AND split_part(pg_read_file('postmaster.pid'), E'\n', 1) = :'pid'
 AND NOT pg_is_in_recovery() AS owned \gset
\if :owned
` + statements + `
\else
 SELECT 1/0;
\endif
`
	args := append(t.connection(), "-X", "-w", "-qAt", "-v", "ON_ERROR_STOP=1",
		"-v", "data_dir="+dir, "-v", "port="+t.port, "-v", "pid="+lines[0], "--single-transaction", "-f", "-", probeDB)
	out, _, err := t.run(filepath.Join(t.bindir, "psql"), t.environment(), args, sql, 10*time.Second)
	if err != nil {
		return "", err
	}
	if !t.stillOwned(pid) {
		return "", fmt.Errorf("warmup postmaster changed during SQL")
	}
	return out, nil
}

func (t nativeTarget) stillOwned(pid string) bool {
	b, err := strictjson.ReadFile(filepath.Join(t.root, ".tmp", "native", "single", "data", "postmaster.pid"), 4096)
	return err == nil && string(b) == pid
}
