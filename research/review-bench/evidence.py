"""Verify files and count human decisions about supplied, already known claims."""
import argparse
import hashlib
import json
import re
from datetime import datetime
from graphlib import CycleError, TopologicalSorter
from pathlib import Path


KINDS = ("strengthening", "counterexample", "independent_repeat")
VERDICTS = ("confirmed", "rejected", "unresolved")
STAGES = ("prepare", "read", "repeat")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def fields(obj, *names):
    require(isinstance(obj, dict) and set(obj) == set(names),
            "expected exactly: " + ", ".join(names))


def unique_keys(pairs):
    obj = dict(pairs)
    require(len(obj) == len(pairs), "duplicate JSON key")
    return obj


def label(value):
    require(isinstance(value, str) and value.strip() == value and value,
            "non-empty text required")
    return " ".join(value.casefold().split())


def instant(value):
    label(value)
    # fromisoformat accepts offsets such as +00:60 and normalizes them.
    # A seal may cross the cutoff if an offset is silently repaired.
    require(re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}"
                         r"(?:\.[0-9]{1,6})?(?:Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])", value)
            and not value.endswith("-00:00"), "timestamp with a known UTC offset required")
    fmt = "%Y-%m-%dT%H:%M:%S" + (".%f" if "." in value else "") + "%z"
    return datetime.strptime(value, fmt)


def digest(blob):
    return hashlib.sha256(blob).hexdigest()


def checked_file(root, ref):
    require(isinstance(ref, dict), "file reference required")
    fields(ref, "path", "sha256", *(["lines"] if "lines" in ref else []))
    name = ref["path"]
    label(name)
    path = root
    for part in name.split("/"):
        require(part not in ("", ".", "..") and "\\" not in part,
                "expected a relative path below the manifest")
        path /= part
        require(not path.is_symlink(), "symlink in evidence path")
    require(path.is_file(), f"missing or non-regular file: {name}")
    blob = path.read_bytes()
    sha = digest(blob)
    require(sha == ref["sha256"], f"SHA-256 mismatch: {name}")
    return blob


def evidence(root, ref):
    """Return file digest, inclusive line range and content identity."""
    blob = checked_file(root, ref)
    name = ref["path"]
    lines = blob.split(b"\n")
    if not lines[-1]:
        lines.pop()
    span = ref.get("lines", [1, len(lines)])
    require(isinstance(span, list) and len(span) == 2 and
            all(type(n) is int for n in span) and 1 <= span[0] <= span[1] <= len(lines),
            f"invalid line range: {name}")
    first, last = span
    selected = b"\n".join(lines[first-1:last]).strip()
    require(selected, f"empty evidence: {name}")
    return ref["sha256"], first, last, digest(selected)


def distinct(a, b):
    require(a[3] != b[3] and (a[0] != b[0] or a[2] < b[1] or b[2] < a[1]),
            "identical or overlapping evidence")


def checked_pair(root, prior, result):
    obs = evidence(root, result["observation"])
    ctrl = evidence(root, result["control"])
    distinct(prior, obs)
    distinct(prior, ctrl)
    distinct(obs, ctrl)
    return frozenset((obs[3], ctrl[3]))


def separate_outputs(root, first, second):
    # An execution can reproduce the very same bytes. It cannot supply
    # the other execution's files, even under a hard link or reversed roles.
    for a in ("observation", "control"):
        for b in ("observation", "control"):
            require(not (root / first[a]["path"]).samefile(root / second[b]["path"]),
                    "reused run output")


class Executions:
    """A repeat has one predecessor. Several reruns can share that predecessor."""

    def __init__(self):
        self.parents = {}
        self.receipts = {}
        self.outputs = {}

    def add(self, root, original, repeat):
        first, second = label(original["run_id"]), label(repeat["run_id"])
        require(first != second and second not in self.parents, "reused repeat run ID")
        self.parents[second] = (first,)
        for key, record in ((first, original), (second, repeat)):
            require(self.receipts.setdefault(key, record) == record,
                    "inconsistent receipts for one run ID")
            for role in ("observation", "control"):
                stat = (root / record[role]["path"]).stat()
                ident = stat.st_dev, stat.st_ino
                require(self.outputs.setdefault(ident, key) == key, "reused run output")

    def check(self):
        try:
            TopologicalSorter(self.parents).prepare()
        except CycleError as error:
            raise ValueError("cycle in execution receipts") from error


def check_repeat(root, prior, result, reader, executions):
    def receipt(ref):
        fields(ref, "path", "sha256")
        record = json.loads(checked_file(root, ref), object_pairs_hook=unique_keys)
        fields(record, "run_id", "reader", "input_sha256", "observation", "control")
        require(record["input_sha256"] == prior[0], "mismatched receipt input")
        checked_pair(root, prior, record)
        return record

    original = receipt(result["original_run"])
    repeat = receipt(result["repeat_run"])
    require(label(original["reader"]) != label(repeat["reader"]) == reader,
            "mismatched or non-independent repeat reader")
    require(all(repeat[k] == result[k] for k in ("observation", "control")),
            "repeat outputs do not match submission")
    executions.add(root, original, repeat)


def count_result(root, prior, result, totals, seen, ident, repeats, run=None):
    require(isinstance(result, dict), "missing adjudication")
    kind = result.get("kind")
    extra = []
    if kind == "independent_repeat":
        extra = ["original_run", "repeat_run"]
        if run is None:
            extra.append("reader")
    fields(result, "kind", "verdict", "observation", "control", *extra)
    verdict = result["verdict"]
    require(kind in KINDS and verdict in VERDICTS, "invalid human adjudication")
    key = checked_pair(root, prior, result)
    if kind == "independent_repeat":
        if run is not None:
            require(run["seconds"]["repeat"] > 0, "missing repeat time")
        reader = label((result if run is None else run)["reader"])
        check_repeat(root, prior, result, reader, repeats)
    require(seen.setdefault(key, ident) == ident, "duplicate evidence pair")
    totals[kind][verdict] += 1


def counters():
    return {k: dict.fromkeys(VERDICTS, 0) for k in KINDS}


def evaluate(path, expected=None):
    require(not path.is_symlink() and path.is_file(), "regular manifest required")
    raw = path.read_bytes()
    sha = digest(raw)
    require(expected is None or expected == sha, "manifest SHA-256 mismatch")
    data = json.loads(raw, object_pairs_hook=unique_keys)
    require(isinstance(data, dict) and data.get("mode") in ("archive", "paired"),
            "expected archive or paired mode")
    paired = data["mode"] == "paired"
    fields(data, "mode", "cases", *(["arms"] if paired else []))
    require(isinstance(data["cases"], list) and data["cases"], "no cases")
    report = {"manifest_sha256": sha, "mode": data["mode"], "decisions": {}}
    if paired:
        arms = data["arms"]
        require(isinstance(arms, list) and len(arms) == 2 and
                label(arms[0]) != label(arms[1]), "two distinct arms required")
        report["arms"] = {a: dict(results=counters(), abstained=0,
                                  seconds=dict.fromkeys(STAGES, 0)) for a in arms}
    else:
        report["observational_only"] = counters()

    ids, claims, seen, repeats = set(), set(), {}, Executions()
    for case in data["cases"]:
        fields(case, "id", "claim", "prior", *(("cutoff", "runs") if paired else ("result",)))
        ident = label(case["id"])
        prior = evidence(path.parent, case["prior"])
        claim = (prior[3], label(case["claim"]))
        require(ident not in ids and claim not in claims, "duplicate case or claim")
        ids.add(ident)
        claims.add(claim)
        if not paired:
            result = case["result"]
            count_result(path.parent, prior, result, report["observational_only"], seen, ident, repeats)
            report["decisions"][case["id"]] = [result["kind"], result["verdict"]]
            continue

        fields(case["runs"], *arms)
        require("lines" not in case["prior"], "paired runs need the complete input")
        cutoff = instant(case["cutoff"])
        readers, decisions, submissions = set(), {}, []
        for arm in arms:
            run = case["runs"][arm]
            fields(run, "reader", "input_sha256", "sealed", "seconds", "result")
            reader = label(run["reader"])
            require(reader not in readers, "same reader in both arms")
            readers.add(reader)
            require(run["input_sha256"] == prior[0] and instant(run["sealed"]) < cutoff,
                    "mismatched or contaminated run")
            total = report["arms"][arm]
            fields(run["seconds"], *STAGES)
            for stage, seconds in run["seconds"].items():
                require(type(seconds) is int and seconds >= 0, "invalid cost")
                total["seconds"][stage] += seconds
            result = run["result"]
            if result is None:
                total["abstained"] += 1
                decisions[arm] = None
                continue
            # Both readers may inspect the same logs, not twice in different cases.
            count_result(path.parent, prior, result, total["results"], seen, ident, repeats, run)
            for other in submissions:
                if "independent_repeat" in (other["kind"], result["kind"]):
                    separate_outputs(path.parent, other, result)
            submissions.append(result)
            decisions[arm] = [result["kind"], result["verdict"]]
        report["decisions"][case["id"]] = decisions
    repeats.check()
    return report


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("manifest", type=Path)
    cli.add_argument("--expect-sha256")
    args = cli.parse_args()
    try:
        print(json.dumps(evaluate(args.manifest, args.expect_sha256), indent=2, sort_keys=True))
    except (OSError, ValueError) as error:
        cli.error(str(error))
