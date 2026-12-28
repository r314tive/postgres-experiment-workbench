#!/usr/bin/env bash
# Run from a checkout or an unpacked macOS build. Only replay our own fixture.
set -euo pipefail

unset CDPATH
root="$(pwd -P)"
plan="$root/examples/review/handoff.json"
mkdir -p generated
work="$(mktemp -d "$root/generated/handoff-test.XXXXXXXX")"
echo "Handoff test: $work"

if [[ $# == 0 ]]; then
  bin="$(realpath "${PGWORKBENCH_BIN:-$root/generated/bin/pgworkbench}")"
elif [[ $# == 1 && $1 == --archive ]]; then
  [[ ! -e .git && -x ./pgworkbench ]]
  bin="$root/pgworkbench"
  # /usr/bin contains git on macOS. Expose just the tools needed by the pack.
  PGWORKBENCH_NATIVE_BINDIR="${PGWORKBENCH_NATIVE_BINDIR:-$(pg_config --bindir)}"
  export PGWORKBENCH_NATIVE_BINDIR
  mkdir "$work/bin"
  for tool in bash python3 realpath; do
    ln -s "$(type -P "$tool")" "$work/bin/$tool"
  done
  for tool in awk basename cmp cut dirname env find grep head id mktemp readlink \
      sed shasum sort stat tail tee touch tr uname wc xargs; do
    ln -s "/usr/bin/$tool" "$work/bin/$tool"
  done
  export PATH="$work/bin:/bin"
  if command -v go || command -v git; then
    echo "Expected a runtime without Go or Git" >&2
    exit 1
  fi
else
  echo 'usage: bash tests/handoff_live.sh [--archive]' >&2
  exit 2
fi
export PGWORKBENCH_ROOT="$root"

run_plan() {
  local input="$1" expected="$2" output archive rc=0
  output="$("$bin" review --handoff "$input")" || rc=$?
  printf '%s\n' "$output" >&2
  if [[ "$expected" == passed ]]; then
    [[ "$rc" == 0 ]] || return 1
  else
    [[ "$rc" == 1 ]] || return 1
  fi
  grep -Fxq 'Handoff: verified' <<<"$output" || return 1
  grep -Fxq "Recorded verdict: $expected" <<<"$output" || return 1
  archive="$(sed -n 's/^Handoff archive: //p' <<<"$output")"
  [[ -f "$archive" ]] || return 1
  printf '%s\n' "$archive"
}

check_report() {
  local report="$1" expected="$2" rows="$3" ids="$4"
  grep -Fx "# SQL change review: $expected" "$report"
  [[ "$(grep -c '^## Trial: ' "$report")" == 3 ]]
  [[ "$(grep -Ec '^Setup files: sha256:[0-9a-f]{64}$' "$report")" == 3 ]]
  [[ "$(grep -Ec '^Initial session settings: sha256:[0-9a-f]{64}$' "$report")" == 3 ]]
  grep -F '**backfill (passed)**' "$report"
  grep -F '**contention (passed)**' "$report"
  grep -F 'Lock expected: blocked; observed: blocked' "$report"
  grep -F 'Lock expected: independent; observed: independent' "$report"
  grep -F 'Rows expected: 0; observed: 0 (PostgreSQL: UPDATE 0)' "$report"
  grep -F "**retention ($expected)**" "$report"
  local summary
  summary="$(sed '/^Batch: /,$d' "$report")"
  [[ "$(grep -Fc "observed \"$ids\"" <<<"$summary")" == 2 ]]
  # Skip the extra detail printed for the first mismatch.
  local steps
  steps="$(sed -n '/^## Trial: retention$/,$p' "$report" | sed -n '/^### Step 2:/,$p')"
  grep -F "Rows expected: 1; observed: $rows (PostgreSQL: DELETE $rows)" <<<"$steps"
  grep -F 'Rows expected: 0; observed: 0 (PostgreSQL: DELETE 0)' <<<"$steps"
  [[ "$(grep -Fxc "    Observed: \"$ids\"" <<<"$steps")" == 2 ]]
}

check_assessment() {
  local input="$1" recorded="$2" outcome="$3" rc=0 log="${1##*/}.assess.log"
  PGWORKBENCH_ROOT=/missing "$bin" report review --handoff received.json --assess "$input" > "$log" 2>&1 || rc=$?
  grep -Fx "Recorded verdict: $recorded" "$log"
  grep -Fx "Local expectations: $outcome" "$log"
  if [[ "$outcome" == match ]]; then
    [[ "$rc" == 0 ]]
  else
    [[ "$rc" == 1 ]]
  fi
}

# The recipient has a trusted binary and pack, not the author's trial files.
receive() {
  local original="$1" expected="$2" rows="$3" ids="$4"
  local dir="$work/recipient-$expected" replay
  mkdir "$dir"
  cp "$original" "$dir/received.json"
  (
    cd "$dir"
    PGWORKBENCH_ROOT=/missing "$bin" report review --handoff received.json > received.md
    check_report received.md "$expected" "$rows" "$ids"
    "$bin" pack init "$dir/installed"
    export PGWORKBENCH_ROOT="$dir/installed"
    cp -R installed/examples/review proposed
    local_plan=proposed/handoff.json
    if [[ "$expected" == failed ]]; then
      if "$bin" report review --handoff received.json --compare "$local_plan" > compare.log 2>&1; then
        echo 'Accepted a different retention predicate' >&2
        exit 1
      fi
      grep -Fx 'Recorded verdict: failed' compare.log
      grep -Fx 'retention step 2 "Apply": sql' compare.log
      grep -Fx 'retention step 3 "Repeat": sql' compare.log
      check_assessment "$local_plan" failed 'not comparable'
      sed 's/ts < date/ts <= date/' installed/examples/review/migrations/retention.sql > proposed/migrations/retention.sql
      # Matching IDs alone still contradict DELETE 2. Accept both locally.
      sed 's/{2,3,4}/{3,4}/g' "$local_plan" > proposed/ids.json
      check_assessment proposed/ids.json failed contradicted
      sed '/"retention":/,$s/"expected_rows": 1/"expected_rows": 2/' proposed/ids.json > proposed/inclusive.json
      check_assessment proposed/inclusive.json failed match
    else
      check_assessment "$local_plan" passed match
      grep -Fx 'Expectations: unchanged' handoff.json.assess.log
      sed 's/"expect_lock": "blocked"/"expect_lock": "independent"/' "$local_plan" > proposed/lock.json
      check_assessment proposed/lock.json passed contradicted
    fi
    "$bin" report review --handoff received.json --compare "$local_plan" | grep -Fx "Recorded verdict: $expected"
    # Keep the migration unchanged. Both expectations, not just the first,
    # must be identified even without a second copy of the author's plan.
    sed '/1=ada,2=lin/s/5=Manual"/5=-"/' "$local_plan" > proposed/edited.json
    check_assessment proposed/edited.json "$expected" contradicted
    if "$bin" report review --handoff received.json --compare proposed/edited.json > edited.log 2>&1; then
      echo 'Accepted changed expectations' >&2
      exit 1
    fi
    grep -Fx "Recorded verdict: $expected" edited.log
    grep -Fx 'backfill step 2 "Apply": expected' edited.log
    grep -Fx 'backfill step 3 "Repeat": expected' edited.log
    [[ "$(grep -c '^backfill step ' edited.log)" == 2 ]]
    "$bin" report review --handoff received.json --input > replay.json
    mv proposed "$work/compared-$expected"
    replay="$(run_plan replay.json "$expected")"
    [[ "$replay" == "$dir/installed/generated/"review.*/handoff.json ]]
    cp "$replay" replayed.json
    "$bin" report review --handoff replayed.json --compare replay.json | grep -Fx "Recorded verdict: $expected"
    "$bin" report review --handoff "$replay" > replay.md
    check_report replay.md "$expected" "$rows" "$ids"
    [[ "$(grep '^Batch: ' received.md)" != "$(grep '^Batch: ' replay.md)" ]]
    for label in 'Setup files' 'Initial session settings'; do
      [[ "$(grep "^$label: " received.md)" == "$(grep "^$label: " replay.md)" ]]
    done
  )
}

first="$(run_plan "$plan" passed)"
receive "$first" passed 1 '{2,3,4}'
if [[ $# == 0 ]]; then
  PGWORKBENCH_TEST_HANDOFF="$first" PGWORKBENCH_TEST_REPLAY="$work/recipient-passed/replayed.json" \
    go test -count=1 ./cmd/pgworkbench -run '^TestHandoffArchives$'
fi

# The same empty retry can follow either a correct or an overbroad delete.
mkdir "$work/inclusive"
cp "$plan" "$work/inclusive/plan.json"
cp -R examples/review/migrations "$work/inclusive/"
sed 's/ts < date/ts <= date/' examples/review/migrations/retention.sql > "$work/inclusive/migrations/retention.sql"
inclusive="$(run_plan "$work/inclusive/plan.json" failed)"
receive "$inclusive" failed 2 '{3,4}'
PGWORKBENCH_ROOT=/missing "$bin" report review --handoff "$first" --assess "$plan" \
  --control "$inclusive" "$work/inclusive/plan.json" > "$work/control.log"
grep -Fx 'Distinguished in: retention' "$work/control.log"
if grep -q '^Not distinguished in:' "$work/control.log"; then
  echo 'Counted an unrelated trial in the control comparison' >&2
  exit 1
fi
grep -Fx 'Negative control: distinguished' "$work/control.log"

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
# Only backfill has a NULL source. Both trials use the changed UPDATE.
PGWORKBENCH_ROOT=/missing "$bin" report review --handoff "$first" --assess "$plan" \
  --control "$failed" "$work/plan.json" > "$work/mixed.log"
grep -Fx 'Distinguished in: backfill' "$work/mixed.log"
grep -Fx 'Not distinguished in: contention' "$work/mixed.log"
grep -Fx 'Negative control: distinguished' "$work/mixed.log"
echo 'PASS: SQL handoff, replay, retention boundary and redundant backfill'
