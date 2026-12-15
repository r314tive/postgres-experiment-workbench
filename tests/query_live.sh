#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
cd "$root"
cli() {
  if [[ -n "${PGWORKBENCH_BIN:-}" ]]; then
    "$PGWORKBENCH_BIN" "$@"
  else
    "${PGWORKBENCH_GO:-go}" run ./cmd/pgworkbench "$@"
  fi
}

# These overrides must not affect the private native cluster or its psql calls.
export POSTGRES_HOST=invalid.invalid PGHOSTADDR=192.0.2.1 PGSERVICE=unused
export POSTGRES_DB=postgres EXPERIMENT_RUN_ID=unrelated EXPERIMENT_METRICS=1
export PGOPTIONS='-c default_transaction_read_only=on'
sql=sql/query-sort.sql
summary="$(cli query "$sql" --expect 10000 --work-mem 64kB,16MB --json)"
archive="$(python3 -I -c '
import json, sys
d = json.load(sys.stdin)
assert d["status"] == "passed"
a, b = d["result"]["observations"]
assert (a["value"], b["value"]) == ("10000", "10000")
assert a["plan"][0]["Plan"]["Temp Written Blocks"] > 0
assert b["plan"][0]["Plan"]["Temp Written Blocks"] == 0
comparison = d["comparison"]
assert comparison["same_result"]
assert any(f["kind"] == "sort" and "disk" in f["text"] and "memory" in f["text"] for f in comparison["findings"])
assert sum(f["kind"] == "temp" for f in comparison["findings"]) == 1
print(d["archive"])
' <<< "$summary")"
work="${archive%/*}"
[[ "$work" == "$root"/generated/query.* && ! -e "$work/pack/.tmp/native/single/data/postmaster.pid" ]]
grep -q 'external merge' "$work/report.md"
grep -q 'quicksort' "$work/report.html"
grep -q 'What changed' "$work/report.md"
grep -q 'Temporary blocks read:' "$work/report.html"
cli report query --archive "$archive" "$work/replay.html"
cmp "$work/report.html" "$work/replay.html"
if cli report query --archive "$archive" "$work/replay.html"; then
  echo 'FAIL: report overwrote existing file' >&2
  exit 1
fi

if summary="$(cli query "$sql" --expect 9999 --json)"; then
  echo 'FAIL: wrong result was accepted' >&2
  exit 1
fi
archive="$(python3 -I -c '
import json, sys
d = json.load(sys.stdin)
assert d["status"] == "failed"
assert d["result"]["observations"][0]["value"] == "10000"
assert d["result"]["failure"].startswith("unexpected result")
print(d["archive"])
' <<< "$summary")"
[[ ! -e "${archive%/*}/pack/.tmp/native/single/data/postmaster.pid" ]]
cli run verify --archive "$archive" | grep 'status=failed'

# A failed second setting must not turn a verified first plan into a
# comparison. The input stays in this test's private directory.
printf '%s\n' "SELECT 1 / CASE WHEN current_setting('work_mem') = '64kB' THEN 1 ELSE 0 END;" > "$work/partial.sql"
if summary="$(cli query "$work/partial.sql" --expect 1 --work-mem 64kB,16MB --json)"; then
  echo 'FAIL: partial comparison succeeded' >&2
  exit 1
fi
archive="$(python3 -I -c '
import json, sys
d = json.load(sys.stdin)
assert d["status"] == "failed" and not d.get("comparison")
first, = d["result"]["observations"]
assert first["work_mem_kb"] == 64 and first["value"] == "1"
assert "work_mem=16384kB (value)" in d["result"]["failure"]
print(d["archive"])
' <<< "$summary")"
[[ ! -e "${archive%/*}/pack/.tmp/native/single/data/postmaster.pid" ]]
cli run verify --archive "$archive" | grep 'status=failed'
echo 'PASS: isolated query, plan comparison, portable HTML and failed assertion'
