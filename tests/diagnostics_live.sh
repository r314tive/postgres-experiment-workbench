#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
: "${POSTGRES_PORT:?set the port of the managed native single runtime}"
: "${PGWORKBENCH_NATIVE_BINDIR:?set the PostgreSQL binary directory}"
export PGWORKBENCH_RUNTIME=native PGWORKBENCH_EXPERIMENT_MODE=1

# Use the same repository settings for both clients. The runtime validates
# runtime.state and verifies the server's data directory before we run SQL.
unset ENV_FILE
"$REPO_DIR/scripts/native_runtime.sh" wait single >/dev/null

output="$("$REPO_DIR/scripts/psql.sh" -w -qA -F '|' \
  -c 'BEGIN READ ONLY' \
  -c "SELECT 'pg-major=' || (current_setting('server_version_num')::integer / 10000)" \
  -f "$REPO_DIR/sql/diagnostics/wal.sql" \
  -f "$REPO_DIR/sql/monitor.sql" \
  -c 'ROLLBACK')"
major="$(sed -n 's/^pg-major=\([0-9][0-9]*\)$/\1/p' <<< "$output")"
[[ "$major" =~ ^[0-9]+$ ]] || { echo 'FAIL: missing PostgreSQL version' >&2; exit 1; }

# Require data, not just column names, in both standalone and monitor output.
expect_rows() {
  if ! awk -F '[|]' -v header="$1" '
      $0 == header { columns = NF; if (getline > 0 && NF == columns) found++ }
      END { exit (found != 2) }
    ' <<< "$output"; then
    echo "FAIL: expected rows from both PostgreSQL $major diagnostics for $1" >&2
    exit 1
  fi
}

expect_rows 'sampled_at|current_wal_lsn|wal_records|wal_fpi|wal_bytes|wal_buffers_full|stats_reset'
extra=''
if ((major >= 18)); then
  expect_rows 'backend_type|context|writes|fsyncs|stats_reset'
  extra='num_done|slru_written|'
else
  expect_rows 'wal_write|wal_sync|stats_reset'
fi
if ((major >= 17)); then
  expect_rows "num_timed|num_requested|${extra}restartpoints_timed|restartpoints_req|restartpoints_done|write_time|sync_time|buffers_written|stats_reset"
  expect_rows 'buffers_clean|maxwritten_clean|buffers_alloc|stats_reset'
else
  expect_rows 'checkpoints_timed|checkpoints_req|checkpoint_write_time|checkpoint_sync_time|buffers_checkpoint|buffers_clean|maxwritten_clean|buffers_backend|buffers_backend_fsync|buffers_alloc|stats_reset'
fi

echo "PASS: WAL and checkpoint diagnostics on PostgreSQL $major"
