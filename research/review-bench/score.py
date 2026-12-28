"""Offline scoring only. Never executes submissions or contacts a reviewer."""
import csv
import json
import re
import sys
from collections import defaultdict
from pathlib import Path

# With python -I the directory of this script isn't on the import path.
if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from evidence import fields, instant, label, require, unique_keys


def validate_labels(labels):
    require(isinstance(labels, dict), "expected adjudicated labels")
    require(len({label(key) for key in labels}) == len(labels), "duplicate finding ID")
    for finding in labels.values():
        require(isinstance(finding, dict), "expected adjudication")
        fields(finding, "prior", "verdict", *(["change_ref"] if "change_ref" in finding else []))
        require(type(finding["prior"]) is bool or finding["prior"] is None, "invalid prior")
        require(finding["verdict"] in ("tp", "fp", "unresolved"), "invalid verdict")
        if "change_ref" in finding:
            label(finding["change_ref"])
            require(finding["verdict"] == "tp", "change requires confirmed finding")


def score(data):
    fields(data, "arms", "cases")
    arms = data["arms"]
    require(isinstance(arms, list) and len(arms) >= 2 and
            len({label(a) for a in arms}) == len(arms), "distinct comparison arms required")
    require(isinstance(data["cases"], list) and data["cases"], "no series")
    counts = {a: dict(tp=0, fp=0, unresolved=0, unique=0, changed=0,
                      minutes=0, empty=0, excluded=0, prior_unknown=0) for a in arms}
    seen = set()
    snapshots = set()
    for case in data["cases"]:
        fields(case, "series", "cutoff", "snapshot", "runs", "labels")
        fields(case["runs"], *arms)
        validate_labels(case["labels"])
        key = label(case["series"])
        require(key not in seen, "duplicate series")
        seen.add(key)
        cutoff = instant(case["cutoff"])
        require(isinstance(case["snapshot"], str) and re.fullmatch("[0-9a-f]{64}", case["snapshot"]),
                "expected snapshot SHA-256")
        require(case["snapshot"] not in snapshots, "duplicate snapshot")
        snapshots.add(case["snapshot"])
        owners = defaultdict(list)
        readers = set()
        for arm, run in case["runs"].items():
            fields(run, "reader", "snapshot", "sealed", "minutes", "findings")
            reader = label(run["reader"])
            require(reader not in readers, "same reader in two arms")
            readers.add(reader)
            if run["snapshot"] != case["snapshot"] or instant(run["sealed"]) >= cutoff:
                raise ValueError("mismatched or contaminated run")
            c = counts[arm]
            require(type(run["minutes"]) is int and 0 <= run["minutes"] <= 60,
                    "expected 0 to 60 active minutes per arm")
            c["minutes"] += run["minutes"]
            ids = run["findings"]
            require(isinstance(ids, list) and
                    all(isinstance(fid, str) and fid in case["labels"] for fid in ids),
                    "missing submission or unadjudicated ID")
            c["empty"] += not ids
            for fid in set(ids):
                f = case["labels"][fid]
                if f["prior"] is not False:
                    c["excluded"] += 1
                    c["prior_unknown"] += f["prior"] is None
                    continue
                verdict = f["verdict"]
                c[verdict] += 1
                if verdict == "tp":
                    owners[fid].append(arm)
                    c["changed"] += bool(f.get("change_ref"))
        for group in owners.values():
            if len(group) == 1:
                counts[group[0]]["unique"] += 1
    for c in counts.values():
        n = c["tp"] + c["fp"]
        all_n = n + c["unresolved"]
        c["precision"] = c["tp"] / n if n else None
        c["lower_bound"] = c["tp"] / all_n if all_n else None
        c["minutes_per_unique"] = c["minutes"] / c["unique"] if c["unique"] else None
    return {"series": len(seen), "arms": counts}


def historical(path):
    """Two retained History columns per topic, not independent submissions."""
    topics = {}
    seen = set()
    pairs = {}
    with path.open(encoding="utf-8", newline="") as stream:
        rows = csv.DictReader(stream, delimiter="\t")
        require(rows.fieldnames == ["topic", "AR_before", "AR_after", "finding", "history",
                                    "mailUTC", "context_before_after", "before_tokens", "after_tokens"],
                "expected the two-version history header")
        for row in rows:
            require(None not in row and all(row.values()), "incomplete history row")
            topic = row["topic"]
            require(re.fullmatch(r"t[1-9][0-9]*", topic) and
                    re.fullmatch(r"F[0-9]{3,}", row["finding"]), "invalid topic or finding")
            key = topic, row["finding"]
            require(key not in seen, "duplicate history")
            seen.add(key)
            url = f"https://autoreviewer.hackorum.dev/p/postgres/t/{topic}/v/"
            versions = []
            for name in ("AR_before", "AR_after"):
                version = re.fullmatch(re.escape(url) + r"([1-9][0-9]*)", row[name])
                require(version, "expected a version link for this topic")
                versions.append(int(version[1]))
            require(versions[0] < versions[1], "unordered history versions")
            require(row["context_before_after"] == "review absent/present",
                    "not the declared before/after comparison")
            instant(row["mailUTC"])
            require(row["mailUTC"].endswith("Z"), "expected UTC mail time")
            tokens = (row["before_tokens"], row["after_tokens"])
            require(all(re.fullmatch(r"[1-9][0-9]{0,2}(?:,[0-9]{3})*|0", n) for n in tokens),
                    "invalid version-level token count")
            pair = versions, row["mailUTC"], tokens
            require(pairs.setdefault(topic, pair) == pair, "inconsistent topic metadata")
            require(re.fullmatch(r"(-|open/[-1]) -> (open/[-1]|fixed/[-0])", row["history"]),
                    "unrecognized history transition")
            early, late = row["history"].split(" -> ")
            c = topics.setdefault(topic, dict(early=0, later_only=0, fixed=0))
            c["early" if early != "-" else "later_only"] += 1
            c["fixed"] += late.startswith("fixed/")
    require(topics, "no history rows")
    return {"observational_only": topics}


if __name__ == "__main__":
    path = Path(sys.argv[1])
    try:
        if path.suffix == ".tsv":
            result = historical(path)
        else:
            result = score(json.loads(path.read_bytes(), object_pairs_hook=unique_keys))
    except (OSError, ValueError) as error:
        sys.exit(str(error))
    print(json.dumps(result, indent=2, sort_keys=True))
