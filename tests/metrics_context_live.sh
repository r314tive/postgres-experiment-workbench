#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
: "${POSTGRES_PORT:?set the port of the managed native single runtime}"
: "${PGWORKBENCH_NATIVE_BINDIR:?set the PostgreSQL binary directory}"
export PGWORKBENCH_RUNTIME=native PGWORKBENCH_EXPERIMENT_MODE=1
unset ENV_FILE METRICS_READY_FILE
cd "$REPO_DIR"
./scripts/native_runtime.sh wait single >/dev/null
out="$(mktemp -d "$REPO_DIR/.tmp/native/single/metrics-test.XXXXXXXX")"
trap 'rm -f -- "$out/standalone.csv" "$out/context.csv"; rmdir -- "$out"' EXIT

# The v2 benchmark collector executes this SQL directly. Standalone and
# benchmark v1 use the shell sampler without the ordinary-run option.
./scripts/psql.sh -q -f sql/metrics_sample.sql |
  awk -F, 'NF != 25 { exit 1 } END { if (NR != 1) exit 1 }'
export METRICS_SAMPLES=1 METRICS_APPEND=0
./scripts/sample_metrics.sh "$out/standalone.csv" >/dev/null
./scripts/sample_metrics.sh --with-context "$out/context.csv" >/dev/null
awk -F, 'NF != 25 { exit 1 } END { if (NR != 2) exit 1 }' "$out/standalone.csv"
awk -F, 'NF != 29 { exit 1 } END { if (NR != 2) exit 1 }' "$out/context.csv"
cmp <(head -n 1 "$out/standalone.csv") <(head -n 1 "$out/context.csv" | cut -d, -f1-25)

expected="$(./scripts/psql.sh -qAt -F ',' -c "
  SELECT d.oid,
         to_char(s.stats_reset AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"'),
         to_char(w.stats_reset AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"'),
         to_char(pg_postmaster_start_time() AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"')
  FROM pg_catalog.pg_database d
  JOIN pg_catalog.pg_stat_database s ON s.datid = d.oid
  CROSS JOIN pg_catalog.pg_stat_wal w
  WHERE d.datname = current_database()")"
actual="$(tail -n 1 "$out/context.csv" | cut -d, -f26-)"
if [[ "$actual" != "$expected" || ! "$actual" =~ ^[1-9][0-9]*,.*\.[0-9]{6}Z$ ]]; then
  echo "FAIL: expected database and WAL context $expected; got $actual" >&2
  exit 1
fi

echo 'PASS: standalone and benchmark CSV width; ordinary run database and WAL context'
