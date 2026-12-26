#!/usr/bin/env bash
# Run from the checkout root with a built binary. Only replay this test's
# own trusted fixture, never an externally supplied handoff.
set -euo pipefail

bin="${PGWORKBENCH_BIN:-$PWD/generated/bin/pgworkbench}"
plan=examples/review/handoff.json
mkdir -p generated
work="$(mktemp -d "$PWD/generated/handoff-test.XXXXXXXX")"

run_plan() {
  local input="$1" expected="$2" output archive rc=0
  output="$("$bin" review --handoff "$input")" || rc=$?
  printf '%s\n' "$output" >&2
  if [[ "$expected" == passed ]]; then
    [[ "$rc" == 0 ]] || return 1
  else
    [[ "$rc" == 1 ]] || return 1
  fi
  grep -Fxq "Handoff: $expected" <<<"$output" || return 1
  archive="$(sed -n 's/^Handoff archive: //p' <<<"$output")"
  [[ -f "$archive" ]] || return 1
  printf '%s\n' "$archive"
}

first="$(run_plan "$plan" passed)"
"$bin" report review --handoff "$first" --compare "$plan" | grep -Fx 'Recorded verdict: passed'
"$bin" report review --handoff "$first" --input > "$work/replay.json"
replay="$(run_plan "$work/replay.json" passed)"
PGWORKBENCH_TEST_HANDOFF="$first" PGWORKBENCH_TEST_REPLAY="$replay" \
  go test -count=1 ./cmd/pgworkbench -run '^TestHandoffArchives$'

# Leave the values unchanged but rewrite the NULL source row on both passes.
cp "$plan" "$work/plan.json"
cp -R examples/review/migrations "$work/"
sed 's/WHERE raw IS NOT NULL AND label IS NULL/WHERE label IS NULL/' \
  examples/review/migrations/backfill.sql > "$work/migrations/backfill.sql"
failed="$(run_plan "$work/plan.json" failed)"
"$bin" report review --handoff "$failed" --compare "$work/plan.json" | grep -Fx 'Recorded verdict: failed'
"$bin" report review --handoff "$failed" > "$work/failed.md"
grep -F 'Rows expected: 2; observed: 3 (PostgreSQL: UPDATE 3)' "$work/failed.md"
grep -F 'Rows expected: 0; observed: 1 (PostgreSQL: UPDATE 1)' "$work/failed.md"
echo 'PASS: SQL handoff, replay, archive integrity and redundant backfill'
