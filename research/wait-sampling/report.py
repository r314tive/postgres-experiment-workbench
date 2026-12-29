"""Recount the captured reads or a fresh Workbench run. No server required."""

from collections import Counter, defaultdict
import hashlib
import json
import math
from pathlib import Path
import random
import statistics
import sys
import tarfile

CAPTURE = Path(__file__).with_name("recorded.jsonl")
PERIOD = 20_000_000  # ns
GRID = {"long": 1, "pulse17": 17, "pulse33": 33, "free": 17}
TRACED = ("aligned", "gaps-a", "gaps-b", "cost-a", "cost-b")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def read_run(path):
    """The CLI verifies the bundle. This additionally binds the separate observations."""
    raw = (path / "observations.jsonl").read_bytes()
    rows = [json.loads(line) for line in raw.splitlines()]
    require(rows and all(row["run"] == path.name for row in rows), "Wrong run")
    updates = 2 * sum(row["attempts"] for row in rows)
    receipt = f"OBSERVATIONS_SHA256 {hashlib.sha256(raw).hexdigest()} trials {len(rows)} updates {updates}"
    with tarfile.open(path / "run.tar.gz", "r:gz") as archive:
        log, = [m for m in archive if m.name == f"{path.name}/workload.log" and m.isfile()]
        require(receipt.encode() in archive.extractfile(log).read().splitlines(),
                f"Observation receipt mismatch for {path.name}")
    return rows


def recount(row):
    """Count requests once even if they have several visible segments or positive reads."""
    stock = row["run"] == "stock"
    slots, attempts = row["slots"], row["attempts"]
    if row["case"] in GRID:
        require(slots == 17 and GRID[row["case"]] == attempts, "Unexpected grid")
    else:
        require(row["case"] == "gaps" and slots > 0 and attempts == 100, "Unexpected workload")
    stats = Counter()
    seen, hits, ordinals = set(), [], []
    if stock:
        holders = set(row["holders"])
        require(len(holders) == len(row["holders"]) == attempts and
                all(isinstance(x, str) and x.isdigit() for x in holders),
                "Expected one unique XID per holder")
    else:
        events = row["waits"]
        requests = row["requests"]
        require(0 <= requests <= attempts, "Unexpected request count")
        previous, last = None, 0
        for key, code, lo, start, end, hi in events:
            require(0 < key <= requests and last <= key <= last + 1 and code >> 24 == 3,
                    "Invalid request ID or lock class")
            require(lo <= start <= end <= hi and (previous is None or previous <= lo),
                    "Overlapping or reversed waits")
            stats["lower"] += end - start
            stats["upper"] += hi - lo
            previous, last = hi, key
        require(last == requests, "Missing request trace")
        stats["requests"] = requests
        stats["segments"] = len(events)

    previous, previous_slot = None, -1
    for sample in row["samples"]:
        slot, lo, hi = sample[:3]
        require(previous_slot < slot <= slots + 1 and lo <= hi and
                (previous is None or previous <= lo), "Invalid read order")
        previous, previous_slot = hi, slot
        if stock:
            _, _, _, hit, xid = sample
            require(isinstance(hit, bool) and (xid == "" or xid in holders), "Unknown holder")
            stats["mismatch"] += int(hit != bool(xid))
            if xid:
                seen.add(xid)
                ordinals.append(row["holders"].index(xid) + 1)
        else:
            _, _, _, code = sample
            hit = code >> 24 == 3
            # A read must fall entirely inside the inner bounds to be definite.
            # Do not silently attribute boundary races to the nearest request.
            definite = [e for e in events if e[3] < lo and hi < e[4]]
            if hit:
                possible = [e for e in events if e[1] == code and e[2] <= hi and e[5] >= lo]
                require(len(possible) == 1 and (not definite or definite == possible),
                        "Unmatched or ambiguous positive read")
                stats["boundary"] += int(not definite)
                seen.add(possible[0][0])
                ordinals.append(possible[0][0])
            else:
                require(not definite, "Negative read inside a recorded lock")
        if hit:
            hits.append(slot)

    stats["skipped"] = slots + 2 - len(row["samples"])
    stats["hits"] = len(hits)
    stats["seen"] = len(seen)
    stats["same17"] = int(not stats["skipped"] and hits == list(range(1, 18)))
    if stats["same17"]:
        expected = {"long": [1] * 17, "pulse17": list(range(1, 18)),
                    "pulse33": list(range(1, 34, 2))}
        stats["pattern"] = int(ordinals == expected.get(row["case"]) and not stats["mismatch"]
                               and (stock or requests == attempts))
    if not stock:
        stats["missed"] = requests - len(seen)
        stats["missed_ns"] = sum(e[4] - e[3] for e in events if e[0] not in seen)
    if row["case"] == "free":
        require(not hits and not seen and not stats["requests"], "Different-row control waited")
    return stats


def interval(rows, key):
    values = [row[key] for row in rows]
    low, high = min(values), max(values)
    return str(low) if low == high else f"{low}..{high}"


def grid(rows, stock):
    n = 5 if stock else 10
    require(Counter(row["case"] for row in rows) == {case: n for case in GRID}, "Incomplete grid")
    phase = rows[0]["phase"]
    require(phase in range(0, PERIOD, 1_000_000) and (stock or phase == 10_000_000)
            and all(row["phase"] == phase for row in rows), "Invalid or mixed grid phase")
    print(f"Sampling every 20 ms at +{phase // 1_000_000} ms")
    groups = defaultdict(list)
    for row in rows:
        groups[row["case"]].append(recount(row))
    print("case      attempts    17 in a row    Lock reads    " +
          ("XIDs seen" if stock else "waits    missed    mean ms in Lock"))
    for name, attempts in GRID.items():
        group = groups[name]
        count = sum(x["same17"] for x in group)
        prefix = f"{name:<9} {attempts:>8} {count:>10}/{n:<3} {interval(group, 'hits'):>12}    "
        if stock:
            print(prefix + interval(group, "seen"))
        else:
            ms = statistics.mean(x["lower"] for x in group) / 1e6
            print(prefix + f"{interval(group, 'requests'):<9}{interval(group, 'missed'):<10}{ms:.2f}")
    if phase == 10_000_000:
        collision = all(any(t["pattern"] for t in groups[k]) for k in ("long", "pulse17", "pulse33"))
        print("All three target patterns observed." if collision else
              "Did not see all three target patterns. Keep this result. Timing can vary.")
    else:
        print("Compare with the default +10 ms run. Only the sampling phase changed.")
    totals = sum((x for group in groups.values() for x in group), Counter())
    print(f"Skipped slots: {totals['skipped']}")
    if stock:
        print(f"Activity/lock snapshot disagreements: {totals['mismatch']}")
        print("XIDs identify sampled holders. Unseen waits cannot be counted from these reads.")
    else:
        print(f"Reads overlapping a timestamp boundary: {totals['boundary']}")


def gaps(groups):
    combined = Counter()
    for name in ("gaps-a", "gaps-b", "combined"):
        if name == "combined":
            stats = combined
        else:
            rows = groups[name]
            require(len(rows) == 12 and all(t["case"] == "gaps" for t in rows), "Incomplete gap run")
            stats = sum((recount(t) for t in rows), Counter())
            combined.update(stats)
        sampled = stats["hits"] * PERIOD
        print(f"{name}: {stats['hits']} Lock reads, {stats['seen']} distinct waits seen, "
              f"{stats['missed']}/{stats['requests']} missed ({stats['missed_ns']/1e9:.3f} s)")
        print(f"  sampled {sampled/1e9:.4f} s, trace [{stats['lower']/1e9:.7f}, "
              f"{stats['upper']/1e9:.7f}] s, skipped slots {stats['skipped']}, "
              f"boundary reads {stats['boundary']}")


def cost(rows, blocks):
    require(len(rows) == blocks + 1, "Incomplete cost run")
    ratios = []
    for index, row in enumerate(rows):
        values = row["elapsed"]
        require(row["case"] == "cost" and row["block"] == index and
                row["attempts"] == 4 * (12000 if index else 1800) and
                set(values) == {"sample", "marked", "both", "all"} and min(values.values()) > 0,
                "Invalid cost block")
        if index:  # block zero warms up every mode
            ratios.append(math.log(values["all"] / values["sample"]))
    rng = random.Random(7415)
    draws = sorted(statistics.fmean(rng.choices(ratios, k=blocks)) for _ in range(10000))
    bounds = statistics.quantiles(draws, n=40, method="inclusive")
    point, low, high = (100 * math.expm1(x) for x in (statistics.fmean(ratios), bounds[0], bounds[-1]))
    print(f"{blocks} paired blocks, full marks vs sampling alone: "
          f"{point:+.2f}% elapsed, 95% bootstrap [{low:+.2f}%, {high:+.2f}%]")


def report(rows):
    groups = defaultdict(list)
    for row in rows:
        group = groups[row["run"]]
        require(row["trial"] == len(group) + 1, "Unexpected trial number")
        group.append(row)
    if set(groups) == {"stock"}:
        grid(groups["stock"], True)
        return
    require(set(groups) == set(TRACED), "Expected all five traced runs")
    grid(groups["aligned"], False)
    gaps(groups)
    cost(groups["cost-a"], 16)
    cost(groups["cost-b"], 48)


if __name__ == "__main__":
    if len(sys.argv) == 1:
        print("Saved PostgreSQL 18.7 observations. No server started.")
        report([json.loads(line) for line in CAPTURE.read_bytes().splitlines()])
    elif len(sys.argv) == 2:
        workspace = Path(sys.argv[1])
        runs = ("stock",) if (workspace / "stock").is_dir() else TRACED
        report([row for name in runs for row in read_run(workspace / name)])
    else:
        sys.exit("Usage: report.py [workspace]")
