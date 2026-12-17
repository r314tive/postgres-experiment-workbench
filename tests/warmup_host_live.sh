#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
cd "$root"
[[ "$(uname -s)" == Darwin ]]
cli="${PGWORKBENCH_BIN:-$root/generated/bin/pgworkbench}"
summary="$("$cli" benchmark warmup --json --host-series --window 2 --min-seconds 2 \
  --max-seconds 3 --max-slope-pct 100 --max-cv-pct 100)"
archive="$(python3 -I -c 'import json,sys; print(json.load(sys.stdin)["archive"])' <<< "$summary")"
work="${archive%/*}"
[[ "$work" == "$root"/generated/warmup.* && ! -e "$work/pack/.tmp/native/single/data/postmaster.pid" ]]

export PGWORKBENCH_ROOT="$archive" PGWORKBENCH_NATIVE_BINDIR="$archive"
replay="$("$cli" benchmark warmup verify --archive "$archive" --json)"
"$cli" run verify --archive "$archive" | grep -F 'run_id="warmup" status=passed'
"$cli" report warmup --archive "$archive" "$work/replay.html"
cmp "$work/report.html" "$work/replay.html"

python3 -I - "$summary" "$replay" <<'PY'
import json, sys, tarfile
live, replay = map(json.loads, sys.argv[1:])
assert replay == {k: v for k, v in live.items() if k not in ("archive_digest", "report", "markdown")}
with tarfile.open(live["archive"], "r:gz") as a:
    r = json.load(a.extractfile("warmup/artifacts/warmup.json"))
assert r["schema_version"] == "pgworkbench.warmup/v3"
points, trace = r["journal"], r["trace"]
host, ends = r["host"]["series"], r["host"]["bookends"]
assert ends == live["host_bookends"]
assert live["status"] in ("stable", "inconclusive")
stable = live["status"] == "stable"
assert ("measure" in host) == stable
assert ("measure" in live["host"]) == stable
assert points[0]["elapsed_ns"] <= ends["before"]["started_ns"] < ends["before"]["finished_ns"] <= host["warmup"]["started_ns"]
assert host["warmup"]["started_ns"] + sum(trace["warmup_ns"]) <= host["warmup"]["finished_ns"] <= points[1]["elapsed_ns"]
if stable:
    assert points[1]["elapsed_ns"] <= host["measure"]["started_ns"]
    assert host["measure"]["started_ns"] + trace["measurement_ns"] <= host["measure"]["finished_ns"] <= points[2]["elapsed_ns"]
assert points[-1]["elapsed_ns"] <= host["recovery"]["started_ns"]
assert host["recovery"]["finished_ns"] <= ends["after"]["started_ns"] < ends["after"]["finished_ns"]
assert 2e9 <= host["recovery"]["finished_ns"] - host["recovery"]["started_ns"] <= 3e9
for phase, p in host.items():
    out = live["host"][phase]
    lo, hi = p["started_ns"], p["finished_ns"]
    samples = p["samples"]
    starts = [s["started_ns"] for s in samples]
    ends = [s["finished_ns"] for s in samples]
    assert all(lo <= s < e <= hi for s, e in zip(starts, ends))
    assert all(a <= b for a, b in zip(ends, starts[1:]))
    gap = max(b-a for a,b in zip([lo]+starts, ends+[hi]))
    longest = max((b-a for a,b in zip(starts,ends)), default=0)
    assert out["samples"] == len(samples) and out["duration_ns"] == hi-lo
    assert out["max_gap_ns"] == gap and out["max_sample_ns"] == longest
    covered = len(samples)>=2 and gap<=1.25e9 and longest<=5e8
    assert out["coverage"] == ("complete" if covered else "incomplete")
    for field in ("load1","pageouts","swapouts"):
        values = [s["reading"][field] for s in samples if field in s["reading"]]
        reset = field != "load1" and any(x>y for x,y in zip(values, values[1:]))
        status = ("counter_reset" if reset else "incomplete" if not covered else
                  "unavailable" if not values else "incomplete" if len(values)!=len(samples) else "complete")
        key = "max" if field=="load1" else "delta"
        expected = {"status":status}
        if status=="complete":
            expected[key] = max(values) if field=="load1" else values[-1]-values[0]
        assert out[field] == expected, (phase, field, out[field], expected)
print("PASS: macOS host phases, counter deltas, recovery bookends, and offline replay")
PY
