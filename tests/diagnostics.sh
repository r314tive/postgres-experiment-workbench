#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

DIAGNOSTICS_LIST="$("$REPO_DIR/scripts/run_diagnostic.sh" list)"
grep -q '^activity$' <<< "$DIAGNOSTICS_LIST"
grep -q '^locks$' <<< "$DIAGNOSTICS_LIST"
grep -q '^index_health$' <<< "$DIAGNOSTICS_LIST"
grep -q '^table_health$' <<< "$DIAGNOSTICS_LIST"
grep -q '^wal$' <<< "$DIAGNOSTICS_LIST"

"$REPO_DIR/scripts/run_diagnostic.sh" show settings | grep -q 'pg_settings'
"$REPO_DIR/scripts/run_diagnostic.sh" show sql/diagnostics/activity.sql | grep -q 'pg_stat_activity'

wal="$("$REPO_DIR/scripts/run_diagnostic.sh" show wal)"
grep -Fxq '\ir diagnostics/wal.sql' "$REPO_DIR/sql/monitor.sql"
grep -Fq "current_setting('server_version_num')::integer >= 170000 AS wal_pg17" <<< "$wal"
grep -Fq "current_setting('server_version_num')::integer >= 180000 AS wal_pg18" <<< "$wal"
grep -Fq "WHERE object = 'wal'" <<< "$wal"
grep -Fq 'FROM pg_catalog.pg_stat_checkpointer' <<< "$wal"
if grep -Eiq 'coalesce|to_jsonb' <<< "$wal"; then
  echo 'FAIL: use native counters; missing statistics must not become zeros' >&2
  exit 1
fi

echo "PASS: diagnostics catalog"
