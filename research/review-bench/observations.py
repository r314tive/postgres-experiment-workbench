"""Score decisions on fixed observations. Equal inputs may have opposite outcomes."""
import argparse
import json
import re
import sys
from pathlib import Path

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from evidence import checked_file, digest, fields, label, require, unique_keys


def invalid_number(value):
    raise ValueError(f"invalid JSON number: {value}")


def check_targets(plan, targets):
    docs = json.loads(plan, object_pairs_hook=unique_keys, parse_constant=invalid_number)
    require(isinstance(docs, list) and len(docs) == 1 and isinstance(docs[0], dict),
            "expected one EXPLAIN")
    for path in targets:
        require(re.fullmatch(r"1(?:\.[1-9][0-9]*)*", path), "expected a plan path")
        node = docs[0].get("Plan")
        for index in path.split(".")[1:]:
            children = node.get("Plans") if isinstance(node, dict) else None
            require(isinstance(children, list) and int(index) <= len(children), "missing plan node")
            node = children[int(index) - 1]
        require(isinstance(node, dict) and isinstance(node.get("Node Type"), str)
                and node["Node Type"].strip(), "missing plan node")


def groups(root, data):
    """The question, exact input and target are all the reader can see."""
    fields(data, "question", "arms", "runs")
    label(data["question"])
    arms = data["arms"]
    require(isinstance(arms, list) and len(arms) >= 2 and
            len({label(a) for a in arms}) == len(arms), "distinct arms required")
    require(isinstance(data["runs"], list) and data["runs"], "no executions")
    seen = set()
    targets = {}
    trace_inputs = set()
    by_input = {}
    for run in data["runs"]:
        fields(run, "id", "input", "trace", "targets")
        key = label(run["id"])
        require(key not in seen, "duplicate execution")
        seen.add(key)
        for ref in (run["input"], run["trace"]):
            fields(ref, "path", "sha256")
        require(checked_file(root, run["trace"]).strip(), "empty trace")
        plan = checked_file(root, run["input"])
        fingerprint = run["input"]["sha256"]
        require(fingerprint != run["trace"]["sha256"], "input used as its own trace")
        require(isinstance(run["targets"], dict) and run["targets"], "missing targets")
        check_targets(plan, run["targets"])
        require(targets.setdefault(fingerprint, set(run["targets"])) == set(run["targets"]),
                "inconsistent targets for the same input")
        source = run["trace"]["sha256"]
        require(source not in trace_inputs, "repeated evidence: supply one trace per execution")
        trace_inputs.add(source)
        for target, row in run["targets"].items():
            fields(row, "observed", "answers")
            require(row["observed"] in ("yes", "no", "unresolved"), "bad observation")
            fields(row["answers"], *arms)
            require(all(x in ("yes", "no", "unknown") for x in row["answers"].values()),
                    "bad decision")
            pair = (fingerprint, target)
            answers, traces = by_input.setdefault(pair, (row["answers"], {}))
            require(answers == row["answers"], "inconsistent decisions for a fixed input")
            traces[source] = (run["id"], row["observed"])
    require(not trace_inputs.intersection(targets), "input reused as a trace")
    return by_input


def classify(observed, answer):
    if len(observed) == 2:
        return "necessary_abstention" if answer == "unknown" else "false_certainty"
    if not observed:
        return "unscored"
    if answer == "unknown":
        return "abstained"
    return "agrees" if answer in observed else "wrong"


def evaluate(path, expected=None):
    require(not path.is_symlink() and path.is_file(), "regular manifest required")
    raw = path.read_bytes()
    fingerprint = digest(raw)
    require(expected is None or expected == fingerprint, "manifest SHA-256 mismatch")
    data = json.loads(raw, object_pairs_hook=unique_keys, parse_constant=invalid_number)
    inputs = groups(path.parent, data)
    arms = data["arms"]
    counts = {arm: dict.fromkeys(("agrees", "wrong", "abstained", "necessary_abstention",
                                  "false_certainty", "unscored"), 0) for arm in arms}
    pairs = {arm: dict(gained=0, lost=0) for arm in arms[:-1]}
    collisions = []
    unresolved = observations = 0
    for (sha, target), (answers, traces) in sorted(inputs.items()):
        observed = {truth for _, truth in traces.values()} - {"unresolved"}
        unresolved += sum(truth == "unresolved" for _, truth in traces.values())
        observations += len(traces)
        if len(observed) == 2:
            collisions.append(dict(sha256=sha, target=target,
                                   runs={run: truth for run, truth in traces.values()}))
        outcomes = {a: classify(observed, y) for a, y in answers.items()}
        for arm, outcome in outcomes.items():
            counts[arm][outcome] += 1
        for arm, pair in pairs.items():
            before, after = outcomes[arm], outcomes[arms[-1]]
            if before == "abstained" and after == "agrees":
                pair["gained"] += 1
            if before == "agrees" and after == "abstained":
                pair["lost"] += 1
    return dict(manifest_sha256=fingerprint, executions=len(data["runs"]), targets=observations,
                unresolved=unresolved, distinct_inputs=len(inputs), collisions=collisions,
                counts=counts, candidate=arms[-1], coverage_vs=pairs)


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("manifest", type=Path)
    cli.add_argument("--expect-sha256")
    args = cli.parse_args()
    try:
        print(json.dumps(evaluate(args.manifest, args.expect_sha256), indent=2, sort_keys=True))
    except (OSError, ValueError) as error:
        cli.error(str(error))
