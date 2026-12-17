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

# Conflicting inherited settings must not reach the private cluster or pgbench.
export PGWORKBENCH_ROOT="$root" ENV_FILE=/not-a-workbench-env
export POSTGRES_HOST=invalid.invalid POSTGRES_DB=postgres EXPERIMENT_RUN_ID=unrelated EXPERIMENT_METRICS=1
export PGHOSTADDR=127.0.0.1 PGPORT=0 PGSERVICE=unused PGOPTIONS='-c default_transaction_read_only=on'
summary="$(cli benchmark warmup --json --min-seconds 3 --max-seconds 6 \
  --window 3 --consecutive 2 --max-slope-pct 4 --max-cv-pct 9)"
archive="$(python3 -I -c 'import json, sys; print(json.load(sys.stdin)["archive"])' <<< "$summary")"
work="${archive%/*}"
[[ "$work" == "$root"/generated/warmup.* && "$archive" == "$work/warmup.tar.gz" ]]
data="$work/pack/.tmp/native/single/data"
[[ -f "$data/PG_VERSION" && ! -e "$data/postmaster.pid" ]]

# Neither verifier needs a workspace, an installed PostgreSQL or a live server.
export PGWORKBENCH_ROOT="$archive" PGWORKBENCH_NATIVE_BINDIR="$archive"
cli run verify --archive "$archive" | grep -F 'run_id="warmup" status=passed'
replay="$(cli benchmark warmup verify --archive "$archive" --json)"
cli report warmup --archive "$archive" "$work/replay.html"
cmp "$work/report.html" "$work/replay.html"
if cli report warmup --archive "$archive" "$work/replay.html"; then
  echo 'FAIL: overwrote replay' >&2
  exit 1
fi
python3 -I - "$summary" "$replay" <<'PY'
import hashlib, json, math, statistics, sys, tarfile
from pathlib import Path

live, replay = map(json.loads, sys.argv[1:])
assert replay == {key: live[key] for key in ("archive", "policy", "status", "result", "dataset")}
assert live["policy"] == dict(min_seconds=3, max_seconds=6, window=3, consecutive=2,
                              max_slope_pct=4, max_cv_pct=9)
archive = Path(live["archive"])
assert archive.parent.stat().st_mode & 0o077 == 0
assert live["archive_digest"] == "sha256:" + hashlib.sha256(archive.read_bytes()).hexdigest()
with tarfile.open(archive, "r:gz") as bundle:
    record = json.load(bundle.extractfile("warmup/artifacts/warmup.json"))
assert record["policy"] == live["policy"]
trace, result = record["trace"], live["result"]
status = live["status"]
assert status == record["status"] == result["decision"]["status"]
assert status in ("stable", "inconclusive")
assert record["schema_version"] == "pgworkbench.warmup/v2"
points = record["journal"]
assert live["dataset"] == {"status": "unchanged", "checkpoints": points}
expected = ["before_warmup", "after_warmup"]
if status == "stable":
    expected.append("after_measurement")
assert [p["phase"] for p in points] == expected
assert points[1]["elapsed_ns"] - points[0]["elapsed_ns"] >= sum(trace["warmup_ns"])
if status == "stable":
    assert points[2]["elapsed_ns"] - points[1]["elapsed_ns"] >= trace["measurement_ns"]
for p in points:
    s = p["snapshot"]
    assert [s[k] for k in ("accounts", "branches", "tellers", "history")] == [100000, 1, 10, 0]
    assert p["guard_ok"] and p["writes"] == p["ddl"] == 0
    content = json.dumps(s, separators=(",", ":")).encode()
    assert p["digest"] == points[0]["digest"] == "sha256:" + hashlib.sha256(content).hexdigest()

def rate(raw, seconds):
    assert f"duration: {seconds} s" in raw.splitlines()
    line, = [s for s in raw.splitlines() if s.startswith("tps = ")]
    return float(line.split()[2])

# The 2-second sample must never enter the probe series or a rolling window.
probes = [rate(raw, 1) for raw in trace["warmup"]]
assert result["tps"] == probes and 4 <= len(probes) <= 6
windows = result["decision"]["windows"]
assert [w["end_second"] for w in windows] == list(range(3, len(probes) + 1))
streak = 0
for w in windows:
    assert streak < 2
    end = w["end_second"]
    sample = probes[end - 3:end]
    mean = statistics.mean(sample)
    slope = (sample[-1] - sample[0]) / 2
    assert math.isclose(w["mean_tps"], mean)
    assert math.isclose(w["slope_pct"], slope * 100 / mean, abs_tol=1e-10)
    assert math.isclose(w["cv_pct"], statistics.pstdev(sample) * 100 / mean, abs_tol=1e-10)
    assert w["stable"] == (abs(w["slope_pct"]) <= 4 and w["cv_pct"] <= 9)
    streak = streak + 1 if w["stable"] else 0
    assert w["streak"] == streak
if status == "stable":
    assert streak == 2 and result["measured_tps"] == rate(trace["measurement"], 2)
    note = "separate 2-second run"
else:
    assert streak < 2 and len(probes) == 6 and "measured_tps" not in result
    assert "measurement" not in trace and "measurement_ns" not in trace
    note = "No measurement was run."
for key in ("report", "markdown"):
    report = Path(live[key]).read_text(encoding="utf-8")
    assert status in report and note in report and points[0]["digest"] in report
print(f"PASS: isolated warmup, {len(probes)} probes, {status}, matching archive replay")
PY
