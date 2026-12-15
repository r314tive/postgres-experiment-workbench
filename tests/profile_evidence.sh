#!/usr/bin/env bash
set -euo pipefail

# Like tests/profiles.sh, this test owns both schemas on a disposable runtime.
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
psql=("$root/scripts/psql.sh" -Atq)

assert_probe() {
  "${psql[@]}" -f "$root/profiles/$1/sql/80_assert_probe.sql"
}

reject_probe() {
  local output
  if output="$(assert_probe "$1" 2>&1)" || ! grep -Fq "$2" <<< "$output"; then
    printf 'FAIL: expected %s rejection: %s\n%s\n' "$1" "$2" "$output" >&2
    exit 1
  fi
}

prepare_profiles() {
  local profile
  for profile in temp-spill jsonb; do
    PROFILE_SIZE=small "$root/scripts/run_profile_sql.sh" "$profile" 00_setup.sql >/dev/null
    PROFILE_SIZE=small "$root/scripts/run_profile_sql.sh" "$profile" 10_run.sql >/dev/null
    assert_probe "$profile"
  done
}

grep -Fxq 'EXPERIMENT_ASSERT_SQL_FILES="profiles/temp-spill/sql/80_assert_probe.sql"' "$root/experiments/temp-spill.env"
grep -Fxq 'EXPERIMENT_ASSERT_SQL_FILES="profiles/jsonb/sql/80_assert_probe.sql"' "$root/experiments/jsonb-indexing.env"
prepare_profiles

"${psql[@]}" -c 'DELETE FROM temp_spill.items WHERE id = 1'
reject_probe temp-spill 'unexpected sort result size'

# The previous spill remains visible in cumulative statistics. A fresh
# one-row sort fits in memory and must fail specifically on missing disk I/O.
"${psql[@]}" -c 'TRUNCATE temp_spill.items; INSERT INTO temp_spill.items (group_id, payload) VALUES (0, md5(1::text));'
if [[ "$("${psql[@]}" -c 'SELECT temp_files > 0 FROM pg_stat_database WHERE datname = current_database()')" != t ]]; then
  echo 'FAIL: stale temp_files counter fixture was not established' >&2
  exit 1
fi
reject_probe temp-spill 'expected this sort to spill to disk'

# Keep row count and indexed documents unchanged, but invalidate one ID.
"${psql[@]}" -c 'UPDATE jsonb_lab.events SET id = -1 WHERE id = 42'
reject_probe jsonb 'unexpected purchase IDs'
"${psql[@]}" -c 'UPDATE jsonb_lab.events SET id = 42 WHERE id = -1'
"${psql[@]}" -c 'DROP INDEX jsonb_lab.events_doc_path_gin_idx'
reject_probe jsonb 'expected this probe to use events_doc_path_gin_idx'
"${psql[@]}" -c 'CREATE INDEX events_doc_path_gin_idx ON jsonb_lab.events (created_at)'
reject_probe jsonb 'expected this probe to use events_doc_path_gin_idx'
# Leave the same two small, verified profiles as tests/profiles.sh for the
# remaining live tests, not the one-row table and the misleading index.
prepare_profiles
echo 'PASS: sort spill and selective GIN execution evidence'
