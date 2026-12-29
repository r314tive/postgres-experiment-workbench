"""Cross-check saved CSV and Workbench observations using only the standard library."""
import csv
import json
from pathlib import Path

root = Path(__file__).resolve().parent


def read(name, header):
    with (root / name).open(newline="", encoding="utf-8") as file:
        rows = csv.reader(file)
        if next(rows) != header:
            raise ValueError(name)
        data = list(rows)
    if [r[0] for r in data] != list(map(str, range(1, 25))):
        raise ValueError(f"{name}: expected ordered unique IDs 1..24")
    if any(len(r) != len(header) for r in data):
        raise ValueError(name)
    return data


def encode(rows):
    return ",".join(key + "=" + "|".join(fields) for key, *fields in rows)


inputs = read("inputs.csv", ["id", "ts", "mask", "rendered"])
runs = []
conditions = []
for version in ("v2", "v3"):
    results = read(version + ".csv", ["id", "result"])
    record = json.loads((root / f"wb-{version}.json").read_text())
    if record["actual"] != [encode(inputs), encode(results)]:
        raise ValueError(f"{version}: Workbench and CSV disagree")
    if record["command_tags"]["Read"] != "UPDATE 24":
        raise ValueError(version)
    conditions.append(record["conditions"])
    runs.append(dict(results))

changed = {k for k in conditions[0] if conditions[0][k] != conditions[1][k]}
if changed != {"postgres_digest"}:
    raise ValueError(changed)
groups = {"new": [], "fixed": [], "persistent": [], "both pass": []}
for key, before in runs[0].items():
    after = runs[1][key]
    if before == "ok":
        label = "both pass" if after == "ok" else "new"
    else:
        label = "fixed" if after == "ok" else "persistent"
    groups[label].append(int(key))
for label, keys in groups.items():
    print(label, len(keys), keys)
if (groups["new"], groups["fixed"], groups["persistent"]) != ([13], [2, 10], [6, 14, 21, 22]):
    raise ValueError("unexpected transition")
