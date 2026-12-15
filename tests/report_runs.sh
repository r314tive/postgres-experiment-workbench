#!/usr/bin/env bash
# Backticks below match literal Markdown code spans.
# shellcheck disable=SC2016
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mkdir -p "$REPO_DIR/.tmp"
FIXTURE="$(mktemp -d "$REPO_DIR/.tmp/report.XXXXXXXX")"
trap 'rm -rf -- "$FIXTURE"' EXIT
RUN_DIR="$FIXTURE/run-a"
REPORT_DIR="$FIXTURE/report-output"
mkdir -p "$RUN_DIR"

cat > "$RUN_DIR/manifest.env" <<'ENV'
run_id=run-a
started_at=2026-01-01T00:00:00Z
experiment_spec_id=smoke
experiment_topology=single
experiment_pg_config=default
profile=smoke
dataset_spec=synthetic/items
workload_spec=sql/smoke-run
background_specs=profile/locks-blocker
ENV

cat > "$RUN_DIR/verdict.env" <<'ENV'
status=passed
message=experiment passed
finished_at=2026-01-01T00:00:02Z
workload_exit=0
assert_exit=0
scan_exit=0
ENV

cat > "$RUN_DIR/metrics.csv" <<'CSV'
sampled_at,database_name,active_sessions,waiting_sessions,lock_waiting_sessions,blocked_sessions,locks_total,locks_waiting,xact_commit,xact_rollback,blks_read,blks_hit,tup_inserted,tup_updated,tup_deleted,deadlocks,temp_files,temp_bytes,wal_records,wal_fpi,wal_bytes
t0,db,1,0,0,0,5,0,10,0,1,100,10,0,0,0,0,0,10,0,100
t1,db,2,1,1,1,8,1,15,0,2,150,40,1,0,0,1,20,20,0,250
CSV

OUT="$("$REPO_DIR/scripts/report_run.sh" "$RUN_DIR")"
grep -q '# Experiment Run Report' <<< "$OUT"
grep -q '| Status | `passed` |' <<< "$OUT"
grep -q '| `wal_bytes` | `100` | `250` | `150` |' <<< "$OUT"

"$REPO_DIR/scripts/report_run.sh" "$RUN_DIR" "$REPORT_DIR/report.md" >/dev/null
grep -q '# Experiment Run Report' "$REPORT_DIR/report.md"
if "$REPO_DIR/scripts/report_run.sh" "$RUN_DIR" "$RUN_DIR/report.md" >/dev/null 2>&1; then
  echo 'FAIL: legacy report writer mutated its immutable run input' >&2
  exit 1
fi

GO_OUT="$(cd "$REPO_DIR" && GOCACHE="$REPO_DIR/.tmp/go-cache" GOMODCACHE="$REPO_DIR/.tmp/go-mod-cache" go run ./cmd/pgworkbench report run "$RUN_DIR")"
grep -q '# Experiment Run Report' <<< "$GO_OUT"
grep -q '| Status | `passed` |' <<< "$GO_OUT"
grep -q '| `wal_bytes` | `100` | `250` | `150` |' <<< "$GO_OUT"

(cd "$REPO_DIR" && GOCACHE="$REPO_DIR/.tmp/go-cache" GOMODCACHE="$REPO_DIR/.tmp/go-mod-cache" \
  go run ./cmd/pgworkbench report run "$RUN_DIR" "$REPORT_DIR/report-go.md") >/dev/null
grep -q '# Experiment Run Report' "$REPORT_DIR/report-go.md"

mkdir "$FIXTURE/no-metrics"
printf 'metrics_enabled="0"\nmetrics_samples="2"\n' > "$FIXTURE/no-metrics/manifest.env"
GO_OUT="$(cd "$REPO_DIR" && GOCACHE="$REPO_DIR/.tmp/go-cache" GOMODCACHE="$REPO_DIR/.tmp/go-mod-cache" go run ./cmd/pgworkbench report run "$FIXTURE/no-metrics")"
grep -q 'Metrics collection was disabled' <<< "$GO_OUT"
grep -q '| Assertion exit | `not recorded` |' <<< "$GO_OUT"
SHELL_OUT="$("$REPO_DIR/scripts/report_run.sh" "$FIXTURE/no-metrics")"
grep -q 'Metrics collection was disabled' <<< "$SHELL_OUT"
grep -q '| Assertion exit | `not recorded` |' <<< "$SHELL_OUT"

expect_exit() {
  local expected="$1" actual=0
  shift
  "$@" >/dev/null 2>&1 || actual=$?
  if [[ "$actual" != "$expected" ]]; then
    printf 'FAIL: expected exit %s, got %s: %s\n' "$expected" "$actual" "$*" >&2
    exit 1
  fi
}

# Starting from another directory must not change raw labels or the base
# directory for relative paths recorded by an external series producer.
mkdir "$FIXTURE/series input"
printf 'id\trun_dir\n1\trun-a\n' > "$FIXTURE/series input/runs.tsv"
(
  cd "$FIXTURE"
  unset PGWORKBENCH_BIN
  OUT="$("$REPO_DIR/scripts/compare_runs.sh" run-a ./run-a)"
  grep -Fq '| Run dir | `run-a` | `./run-a` |' <<< "$OUT"
  OUT="$("$REPO_DIR/scripts/summarize_runs.sh" -- 'series input')"
  grep -Fq '| Runs | `1` |' <<< "$OUT"
)

# Model a release archive without Go and an unrelated pgworkbench on PATH.
pack="$FIXTURE/release pack"
mkdir -p "$pack/scripts" "$FIXTURE/tools" "$FIXTURE/unbuilt/scripts"
cp "$REPO_DIR"/scripts/{report_run,compare_runs,summarize_runs,compare_run_history,report_cli}.sh "$pack/scripts/"
cp "$REPO_DIR"/scripts/{report_run,report_cli}.sh "$FIXTURE/unbuilt/scripts/"
printf '{}\n' > "$pack/pgworkbench-pack.json"
printf '{}\n' > "$FIXTURE/unbuilt/pgworkbench-pack.json"
for tool in bash dirname cat; do
  ln -s "$(command -v "$tool")" "$FIXTURE/tools/$tool"
done
ln -s "$RUN_DIR" "$pack/alias"
GOCACHE="$REPO_DIR/.tmp/go-cache" GOMODCACHE="$REPO_DIR/.tmp/go-mod-cache" \
  go -C "$REPO_DIR" build -o "$pack/pgworkbench" ./cmd/pgworkbench
ln -s "$pack/pgworkbench" "$FIXTURE/tools/pgworkbench"
(
  cd "$FIXTURE"
  unset PGWORKBENCH_BIN
  export PATH="$FIXTURE/tools" PGWORKBENCH_ROOT=/missing
  for wrapper in report_run compare_runs summarize_runs compare_run_history; do
    expect_exit 0 "$pack/scripts/$wrapper.sh" --help
    expect_exit 2 "$pack/scripts/$wrapper.sh"
  done
  expect_exit 2 "$pack/scripts/summarize_runs.sh" --bad-option
  expect_exit 1 "$pack/scripts/compare_run_history.sh" --output
  expect_exit 127 "$FIXTURE/unbuilt/scripts/report_run.sh" run-a
  PGWORKBENCH_BIN="$pack/pgworkbench" expect_exit 0 "$FIXTURE/unbuilt/scripts/report_run.sh" run-a
  "$pack/scripts/report_run.sh" run-a generated/report.md >/dev/null
  "$pack/scripts/compare_run_history.sh" --output generated/history.md -- 'series input' >/dev/null
  expect_exit 1 "$pack/scripts/report_run.sh" run-a generated/report.md
  expect_exit 1 "$pack/scripts/summarize_runs.sh" --output alias/new/report.md 'series input'
  expect_exit 1 "$pack/scripts/compare_run_history.sh" --output "$FIXTURE/series input/extra.md" 'series input'
)
[[ ! -e "$RUN_DIR/new" && ! -e "$FIXTURE/series input/extra.md" ]]
grep -q '# Experiment Run Report' "$pack/generated/report.md"
grep -q '# Run History Comparison' "$pack/generated/history.md"

echo "PASS: run reports"
