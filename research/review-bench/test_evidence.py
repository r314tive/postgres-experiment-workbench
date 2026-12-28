import copy
import hashlib
import json
import os
import tempfile
import unittest
from pathlib import Path

from evidence import evaluate


class Evidence(unittest.TestCase):
    def file(self, name, data):
        (self.root / name).write_bytes(data)
        return {"path": name, "sha256": hashlib.sha256(data).hexdigest()}

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.path = self.root / "case.json"
        self.result = {"kind": "strengthening", "verdict": "confirmed",
                       "observation": self.file("patch.log", b"patched: 4\n"),
                       "control": self.file("base.log", b"base: 1\n")}
        self.case = {"id": "p1", "claim": "Known effect with an extra control",
                     "prior": self.file("prior.txt", b"AR: extra scans\n"),
                     "result": self.result}
        self.data = {"mode": "archive", "cases": [self.case]}

    def evaluate(self, pinned=None):
        self.path.write_text(json.dumps(self.data))
        return evaluate(self.path, pinned)

    def paired(self):
        run = {"reader": "A", "input_sha256": self.case["prior"]["sha256"],
               "sealed": "2026-01-01T10:00:00Z",
               "seconds": {"prepare": 5, "read": 20, "repeat": 10},
               "result": self.case.pop("result")}
        other = dict(copy.deepcopy(run), reader="B")
        self.data.update(mode="paired", arms=["psql", "wb"])
        self.case.update(cutoff="2026-01-01T12:00:00Z", runs={"psql": run, "wb": other})
        return other

    def receipt(self, run_id, reader, observation, control, filename=None, **changes):
        record = dict(run_id=run_id, reader=reader, input_sha256=self.case["prior"]["sha256"],
                      observation=observation, control=control)
        record.update(changes)
        return self.file(filename or run_id + ".json", json.dumps(record).encode())

    def repeat(self, result, reader):
        original = self.receipt("first", "A", result["observation"], result["control"])
        # A deterministic rerun may have byte-identical outputs.
        obs = self.file("new-patch.log", b"patched: 4\n")
        ctrl = self.file("new-base.log", b"base: 1\n")
        result.update(kind="independent_repeat", observation=obs, control=ctrl,
                      original_run=original, repeat_run=self.receipt("second", reader, obs, ctrl))

    def test_known_not_new_and_no_truth_from_hash(self):
        report = self.evaluate()
        self.assertNotIn("arms", report)
        counts = report["observational_only"]
        self.assertEqual(counts["strengthening"]["confirmed"], 1)
        self.assertNotIn("unique", counts)
        self.result.update(kind="counterexample", verdict="unresolved")
        counts = self.evaluate()["observational_only"]
        self.assertEqual(counts["counterexample"], dict(confirmed=0, rejected=0, unresolved=1))
        self.result.update(kind="independent_repeat", verdict="rejected")
        with self.assertRaises(ValueError):
            self.evaluate()
        self.result["reader"] = "C"
        with self.assertRaises(ValueError):
            self.evaluate()
        self.repeat(self.result, "C")
        self.assertEqual(self.evaluate()["observational_only"]["independent_repeat"]["rejected"], 1)

    def test_file_tampering_and_manifest_substitution(self):
        pinned = self.evaluate()["manifest_sha256"]
        self.evaluate(pinned)
        r = self.result
        r["observation"], r["control"] = r["control"], r["observation"]
        with self.assertRaisesRegex(ValueError, "manifest SHA"):
            self.evaluate(pinned)
        for name in ("patch.log", "base.log", "prior.txt"):
            old = (self.root / name).read_bytes()
            self.file(name, old + b"!")
            with self.assertRaisesRegex(ValueError, "SHA-256 mismatch"):
                self.evaluate()
            self.file(name, old)

    def test_references(self):
        (self.root / "link").symlink_to(self.root)
        for name in ("link/base.log", "../base.log", str(self.root / "base.log"),
                     "./base.log", "missing", ""):
            self.result["control"]["path"] = name
            with self.subTest(path=name), self.assertRaises(ValueError):
                self.evaluate()
        ref = self.file("log", b"base\npatched\n")
        self.result.update(control=dict(ref, lines=[1, 1]), observation=dict(ref, lines=[2, 2]))
        self.evaluate()
        for bad in ([1, 2], [2, 2], [2, 1], [True, 1], [0, 1], [3, 3]):
            self.result["control"]["lines"] = bad
            with self.subTest(lines=bad), self.assertRaises(ValueError):
                self.evaluate()
        self.result["control"] = self.file("copy", b"patched\n")
        with self.assertRaises(ValueError):
            self.evaluate()

    def test_duplicates_and_omissions(self):
        self.path.write_text(json.dumps(self.data).replace("{", '{"mode":"paired",', 1))
        with self.assertRaisesRegex(ValueError, "duplicate JSON"):
            evaluate(self.path)
        for extra in ({}, {"id": "second"}, {"id": "second", "claim": "renamed"}):
            self.data["cases"] = [self.case, dict(self.case, **extra)]
            with self.assertRaisesRegex(ValueError, "duplicate"):
                self.evaluate()
        self.data["cases"] = [self.case]
        for key in list(self.result):
            old = self.result.pop(key)
            with self.subTest(key=key), self.assertRaises(ValueError):
                self.evaluate()
            self.result[key] = old

    def test_pair_shared_input_not_independent_repeat(self):
        other = self.paired()
        report = self.evaluate()
        self.assertNotIn("observational_only", report)
        self.assertEqual(report["arms"]["wb"]["seconds"]["read"], 20)
        other["result"]["kind"] = "independent_repeat"
        with self.assertRaises(ValueError):
            self.evaluate()
        self.repeat(other["result"], "B")
        self.assertEqual(self.evaluate()["arms"]["wb"]["results"]["independent_repeat"]["confirmed"], 1)
        other["result"] = None
        self.assertEqual(self.evaluate()["arms"]["wb"]["abstained"], 1)
        del self.case["runs"]["wb"]
        with self.assertRaises(ValueError):
            self.evaluate()

    def test_receipt_identity_input_and_roles(self):
        other = self.paired()
        result = other["result"]
        self.repeat(result, "B")
        obs, ctrl = result["observation"], result["control"]
        for ref in (self.receipt("FIRST", "B", obs, ctrl, filename="alias.json"),
                    self.receipt("another", "a", obs, ctrl),
                    self.receipt("wrong-reader", "C", obs, ctrl),
                    self.receipt("reversed", "B", ctrl, obs),
                    self.receipt("wrong-input", "B", obs, ctrl, input_sha256="wrong"),
                    dict(result["repeat_run"], lines=[1, 1]),
                    dict(result["repeat_run"], sha256="wrong")):
            result["repeat_run"] = ref
            with self.subTest(path=ref["path"]), self.assertRaises(ValueError):
                self.evaluate()

    def test_repeat_without_observation_or_cost(self):
        other = self.paired()
        result = other["result"]
        self.repeat(result, "B")
        self.case["runs"]["psql"]["result"] = None
        # A peer's abstention does not replace the original execution.
        self.evaluate()
        other["seconds"]["repeat"] = 0
        with self.assertRaisesRegex(ValueError, "missing repeat time"):
            self.evaluate()
        other["seconds"]["repeat"] = 1
        self.file("patch.log", b"changed")
        with self.assertRaisesRegex(ValueError, "SHA-256 mismatch: patch.log"):
            self.evaluate()
        del result["original_run"]
        with self.assertRaisesRegex(ValueError, "original_run"):
            self.evaluate()

    def test_repeat_not_credited_twice(self):
        self.result["reader"] = "B"
        self.repeat(self.result, "B")
        other = copy.deepcopy(self.case)
        other.update(id="p2", claim="Another question")
        obs = self.file("extra.log", b"additional measurement")
        ctrl = self.file("other.log", b"additional control")
        other["result"].update(observation=obs, control=ctrl,
                               repeat_run=self.receipt("SECOND", "B", obs, ctrl, "other.json"))
        self.data["cases"].append(other)
        with self.assertRaisesRegex(ValueError, "reused repeat run ID"):
            self.evaluate()

    def test_reverse_repeat_cycle_is_not_two_executions_after_the_original(self):
        self.result["reader"] = "B"
        # Give each execution a different outcome so content deduplication
        # alone cannot discover A -> B -> A.
        original = self.file("patch.log", b"patched: 3\n")
        self.result["observation"] = original
        ctrl = self.result["control"]
        self.repeat(self.result, "B")
        other = dict(self.result, reader="A", observation=original, control=ctrl,
                     original_run=self.result["repeat_run"], repeat_run=self.result["original_run"])
        self.data["cases"].append(dict(self.case, id="p2", claim="Other claim", result=other))
        for _ in range(2):
            with self.assertRaisesRegex(ValueError, "cycle"):
                self.evaluate()
            self.data["cases"].reverse()

    def test_distinct_repeats_need_distinct_executions(self):
        self.result["reader"] = "B"
        self.repeat(self.result, "B")
        other = copy.deepcopy(self.case)
        other.update(id="p2", claim="Another question")
        self.data["cases"].append(other)
        obs = self.file("different.log", b"new evidence")
        ctrl = self.file("different-control.log", b"new control")
        result = other["result"]
        result.update(observation=obs, control=ctrl, repeat_run=self.receipt("third", "B", obs, ctrl))
        # Sharing a single original across distinct attempts is fine.
        self.evaluate()
        os.link(self.root / "new-base.log", self.root / "hardlink")
        alias = dict(self.result["control"], path="hardlink")
        result.update(control=alias, repeat_run=self.receipt("fourth", "B", obs, alias))
        with self.assertRaisesRegex(ValueError, "reused run output"):
            self.evaluate()

    def test_receipt_chain_may_be_reported_out_of_order(self):
        self.result["reader"] = "B"
        self.repeat(self.result, "B")
        obs = self.file("third.log", b"measurement 3")
        ctrl = self.file("third-control.log", b"control 3")
        result = dict(self.result, observation=obs, control=ctrl, reader="C",
                      original_run=self.result["repeat_run"],
                      repeat_run=self.receipt("third", "C", obs, ctrl))
        self.data["cases"].insert(0, dict(self.case, id="p2", claim="Other claim", result=result))
        self.evaluate()
        result["original_run"] = self.receipt("second", "A", self.result["observation"],
                                               self.result["control"], filename="conflict.json")
        with self.assertRaisesRegex(ValueError, "inconsistent receipts"):
            self.evaluate()

    def test_repeat_cannot_relabel_or_reuse_outputs(self):
        result = self.paired()["result"]
        self.repeat(result, "B")
        obs, ctrl = self.result["observation"], self.result["control"]
        os.link(self.root / "base.log", self.root / "alias")
        fresh = result["observation"]
        for a, b in ((ctrl, obs), (fresh, ctrl), (fresh, dict(ctrl, path="alias"))):
            result.update(observation=a, control=b, repeat_run=self.receipt("new", "B", a, b))
            with self.assertRaisesRegex(ValueError, "reused run output"):
                self.evaluate()
        # Even with an unrelated original, neither output may be the peer's.
        result["original_run"] = self.receipt("older", "C",
                                              self.file("old-obs", b"4"), self.file("old-ctrl", b"1"))
        with self.assertRaisesRegex(ValueError, "reused run output"):
            self.evaluate()

    def test_invalid_pair(self):
        other = self.paired()
        for field, value in (("reader", "a"), ("input_sha256", "other"),
                             ("sealed", self.case["cutoff"]), ("sealed", "2026-01-01"),
                             ("seconds", dict(other["seconds"], read=True))):
            old = other[field]
            other[field] = value
            with self.subTest(field=field), self.assertRaises(ValueError):
                self.evaluate()
            other[field] = old
