#!/usr/bin/env bash
set -euo pipefail

# Installed as pgbench only in this test's private bindir. The real driver
# still initializes the dataset and runs every requested one-second probe.
if [[ ${BASH_SOURCE[0]##*/} == pgbench ]]; then
  bin="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
  pack="$(pwd -P)"
  [[ "$pack" == "${bin%/*}"/warmup.*/pack && "$bin" == */generated/warmup-tools.* ]]
  [[ "$1 $2 $3" == "-h 127.0.0.1 -p" && "$4" =~ ^[0-9]+$ && "$5 $6" == "-U postgres" ]]
  [[ "${!#}" == pg_experiment_workbench && "$PGREQUIREAUTH" == scram-sha-256 ]]
  [[ "$PGOPTIONS" =~ ^-c\ search_path=(warmup_[0-9a-f]{32})(\ -c\ default_transaction_read_only=on)?$ ]]
  schema="${BASH_REMATCH[1]}"
  data="$pack/.tmp/native/single/data"
  [[ -f "$data/postmaster.pid" && "$(cd "$data" && pwd -P)" == "$data" ]]
  pid="$(head -n 1 "$data/postmaster.pid")"
  [[ "$pid" =~ ^[0-9]+$ && "$(sed -n '4p' "$data/postmaster.pid")" == "$4" ]]
  if [[ " $* " == *' -i '* ]]; then
    ln -s "$pack" "$bin/pack"
  else
    [[ "$pack" -ef "$bin/pack" ]]
    if [[ " $* " == *' -T 2 '* ]]; then
      touch "$bin/measured"
      [[ -e "$bin/late" ]]
    else
      [[ " $* " == *' -T 1 '* ]]
      if [[ -e "$bin/changed" || -e "$bin/late" ]]; then
        exec "$bin/real/pgbench" "$@"
      fi
    fi
    ddl=false late=false
    if [[ -e "$bin/ddl" ]]; then ddl=true; fi
    if [[ -e "$bin/late" ]]; then late=true; fi
    "$bin/psql" "${@:1:6}" -d pg_experiment_workbench -X -w -qAt -v ON_ERROR_STOP=1 \
      -v ddl="$ddl" -v late="$late" -v data="$data" -v port="$4" -v pid="$pid" -v schema="$schema" <<'SQL'
BEGIN READ WRITE;
SELECT current_database() = 'pg_experiment_workbench' AND current_user = 'postgres'
   AND inet_server_addr() = '127.0.0.1'::inet AND inet_server_port() = :'port'::integer
   AND current_setting('data_directory') = :'data' AND current_schema() = :'schema'
   AND split_part(pg_read_file('postmaster.pid'), E'\n', 1) = :'pid' AS owned \gset
\if :owned
  SAVEPOINT discarded;
  TRUNCATE :"schema".pgbench_history;
  ROLLBACK TO discarded;
  \if :ddl
    CREATE INDEX transient_idx ON :"schema".pgbench_branches (bbalance);
    DROP INDEX :"schema".transient_idx;
  \else
    UPDATE :"schema".pgbench_accounts SET abalance = 1 WHERE aid = 1 AND abalance = 0 RETURNING aid \gset
    \if :late
      -- Leave the new value visible for the final checkpoint.
    \else
      UPDATE :"schema".pgbench_accounts SET abalance = 0 WHERE aid = 1 AND abalance = 1 RETURNING aid \gset
    \endif
  \endif
\else
  SELECT 1/0;
\endif
COMMIT;
SQL
    touch "$bin/changed"
  fi
  exec "$bin/real/pgbench" "$@"
fi

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
cd "$root"
cli="${PGWORKBENCH_BIN:-$root/generated/bin/pgworkbench}"
real="${PGWORKBENCH_NATIVE_BINDIR:-$(pg_config --bindir)}"
[[ "$real" == /* && -x "$cli" && -d generated && ! -L generated ]]
bin="$(mktemp -d "$root/generated/warmup-tools.XXXXXXXX")"
mode="${1:-restore}"
case "$mode" in
  restore|late|ddl) touch "$bin/$mode" ;;
  *) exit 2 ;;
esac
for tool in initdb pg_ctl pg_isready psql postgres createdb pg_config; do
  ln -s "$real/$tool" "$bin/$tool"
done
ln -s "$real" "$bin/real"
install -m 700 "$root/tests/warmup_mutation.sh" "$bin/pgbench"

export PGWORKBENCH_NATIVE_BINDIR="$bin" PGWORKBENCH_ROOT="$root"
if live="$("$cli" benchmark warmup --json --min-seconds 2 --max-seconds 3 --window 2 \
  --max-cv-pct 100 --max-slope-pct 100)"; then
  echo 'FAIL: restored mutation accepted' >&2
  exit 1
fi
[[ -f "$bin/changed" && ! -e "$bin/pack/.tmp/native/single/data/postmaster.pid" ]]
if [[ "$mode" == late ]]; then
  [[ -f "$bin/measured" ]]
else
  [[ ! -e "$bin/measured" ]]
fi
archive="$(python3 -I -c 'import json, sys; print(json.load(sys.stdin)["archive"])' <<< "$live")"
[[ "${archive%/*}/pack" -ef "$bin/pack" ]]
export PGWORKBENCH_ROOT="$archive" PGWORKBENCH_NATIVE_BINDIR="$archive"
"$cli" run verify --archive "$archive" | grep -F 'run_id="warmup" status=failed'
replay="$("$cli" benchmark warmup verify --archive "$archive" --json)"
"$cli" report warmup --archive "$archive" "${archive%/*}/failed-replay.html"
cmp "${archive%/*}/report.html" "${archive%/*}/failed-replay.html"
python3 -I - "$live" "$replay" "$mode" <<'PY'
import json, sys
from pathlib import Path
live, replay = map(json.loads, sys.argv[1:3])
mode = sys.argv[3]
assert live["status"] == replay["status"] == "failed"
assert "result" not in live and "result" not in replay
dataset = live["dataset"]
assert dataset == replay["dataset"] and dataset["status"] == "changed"
points = dataset["checkpoints"]
assert all(p["guard_ok"] for p in points)
assert [p["phase"] for p in points[:2]] == ["before_warmup", "after_warmup"]
before, after = points[0], points[-1]
assert before["writes"] == before["ddl"] == 0
assert "No verified TPS" in Path(live["report"]).read_text()
if mode == "late":
    assert len(points) == 3 and after["phase"] == "after_measurement"
    assert before["digest"] == points[1]["digest"] != after["digest"]
    assert after["writes"] == 1 and "data invariants" in dataset["changes"]
    print("PASS: same-count data change invalidated the measurement")
else:
    assert len(points) == 2 and before["digest"] == after["digest"]
    assert (after["writes"], after["ddl"]) == ((0, 2) if mode == "ddl" else (2, 0))
    print(f"PASS: {mode} recorded despite matching snapshots; rollback ignored, no measurement")
PY
