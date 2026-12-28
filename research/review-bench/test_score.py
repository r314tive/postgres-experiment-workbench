import copy
import hashlib
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from score import historical, score

ROOT = Path(__file__).parent


class Replay(unittest.TestCase):
    def setUp(self):
        self.data = json.loads((ROOT / "example.json").read_text())
        self.case = self.data["cases"][0]

    def test_history(self):
        path = ROOT / "history.tsv"
        self.assertEqual(hashlib.sha256(path.read_bytes()).hexdigest(),
                         "e1bc6a244ccf5bb905151fb15cd41b90b0985ab28f7b5657704d88784bb8053a")
        result = historical(path)["observational_only"]
        self.assertEqual({k: tuple(v.values()) for k, v in result.items()},
                         {"t254548": (11, 3, 1), "t260328": (8, 4, 2), "t260628": (8, 5, 3)})

    def test_bad_history(self):
        header, first, second = (ROOT / "history.tsv").read_text().splitlines()[:3]
        with tempfile.TemporaryDirectory() as work:
            path = Path(work) / "history.tsv"
            for bad in [
                "", first + "\n" + first,
                first + "\tmore", first.rsplit("\t", 1)[0],
                first.replace("/v/2", "/v/5"), first.replace("/v/2", "/v/4"),
                first.replace("/t254548/", "/t254549/"),
                first.replace("https://", "https://other.invalid/"),
                first.replace("absent/present", "present/present"),
                first.replace("fixed/0", "fixd/0"), first.replace("F001", "F1"),
                first.replace("65,733,043", "65,7,33,043"),
                first + "\n" + second.replace("23:58", "23:59"),
                first + "\n" + second.replace("65,733,043", "65,733,042"),
                first + "\n" + second.replace("/v/4", "/v/5")
            ]:
                # The last group is valid in isolation, but changes the
                # comparison partway through the same thread.
                path.write_text(header + "\n" + bad + "\n")
                with self.subTest(row=bad), self.assertRaises(ValueError):
                    historical(path)

    def test_score(self):
        arms = score(self.data)["arms"]
        self.assertEqual(arms["manual"]["excluded"], 1)
        self.assertIsNone(arms["manual"]["minutes_per_unique"])
        a = arms["second"]
        self.assertEqual((a["unique"], a["precision"], a["lower_bound"], a["changed"]),
                         (1, 2/3, .5, 1))

    def test_closed(self):
        for field, value in [("sealed", self.case["cutoff"]), ("snapshot", "other")]:
            run = self.case["runs"]["manual"]
            old = run[field]
            run[field] = value
            with self.assertRaises(ValueError):
                score(self.data)
            run[field] = old
        del self.case["runs"]["manual"]
        with self.assertRaises(ValueError):
            score(self.data)

    def test_abstain(self):
        self.case["runs"]["manual"]["findings"] = []
        arm = score(self.data)["arms"]["manual"]
        self.assertIsNone(arm["precision"])
        self.assertEqual(arm["empty"], 1)

    def test_one_snapshot_is_one_series(self):
        extra = copy.deepcopy(self.case)
        extra["series"] = "renamed-delete"
        self.data["cases"].append(extra)
        with self.assertRaisesRegex(ValueError, "duplicate snapshot"):
            score(self.data)

        # Finding IDs are local to the series. Two different inputs may
        # both have a "boundary" issue.
        extra["snapshot"] = hashlib.sha256(b"fixture-2").hexdigest()
        for run in extra["runs"].values():
            run["snapshot"] = extra["snapshot"]
        report = score(self.data)
        self.assertEqual(report["series"], 2)
        self.assertEqual(report["arms"]["second"]["unique"], 2)

    def test_active_minutes_budget(self):
        self.case["runs"]["manual"]["minutes"] = 60
        self.assertEqual(score(self.data)["arms"]["manual"]["minutes"], 60)
        self.case["runs"]["manual"]["minutes"] = 61
        with self.assertRaises(ValueError):
            score(self.data)

    def test_seal_time_is_a_real_instant_before_cutoff(self):
        run = self.case["runs"]["manual"]
        # Offset and UTC spellings of the same instant are a tie.
        for bad in ("2026-01-02T03:00:00+03:00", "2026-01-01T10:00:00+00:60",
                    "2026-01-01T10:00:00+03:00:01", "2026-01-01T10:00:00",
                    "2026-01-01T10:00:00.1234567Z", "2026-01-01T10:00:00-00:00"):
            run["sealed"] = bad
            with self.subTest(value=bad), self.assertRaises(ValueError):
                score(self.data)
        run["sealed"] = "2026-01-02T02:59:59.999999+03:00"
        self.assertEqual(score(self.data)["series"], 1)
        run["sealed"] = "2026-01-01T23:59:59.1Z"
        self.assertEqual(score(self.data)["series"], 1)

    def test_same_question_without_an_independent_reproducer(self):
        self.case["runs"]["manual"]["findings"].append("null")
        arms = score(self.data)["arms"]
        for arm in arms.values():
            self.assertEqual((arm["tp"], arm["unique"], arm["changed"]), (2, 0, 1))
        del self.case["labels"]["null"]["change_ref"]
        self.case["labels"]["null"]["verdict"] = "unresolved"
        arms = score(self.data)["arms"]
        self.assertEqual(arms["manual"]["unresolved"], 1)
        self.assertEqual(arms["second"]["unresolved"], 2)

    def test_duplicate_submission_cannot_erase_the_other_finding(self):
        blob = json.dumps(self.data).replace('"findings": ["boundary", "known"]',
                                            '"findings":["boundary"], "findings":[]')
        with tempfile.TemporaryDirectory() as work:
            path = Path(work) / "run.json"
            path.write_text(blob)
            proc = subprocess.run([sys.executable, "-IB", ROOT / "score.py", path],
                                  text=True, capture_output=True)
            self.assertNotEqual(proc.returncode, 0)
            self.assertFalse(proc.stdout)
            self.assertIn("duplicate JSON key", proc.stderr)

    def test_prior_unknown_is_not_independent_or_false(self):
        self.case["labels"]["null"]["prior"] = None
        a = score(self.data)["arms"]["second"]
        self.assertEqual((a["unique"], a["excluded"], a["prior_unknown"]), (0, 1, 1))
        for value in (0, "false", []):
            self.case["labels"]["null"]["prior"] = value
            with self.subTest(value=value), self.assertRaises(ValueError):
                score(self.data)

    def test_aliases_and_unmatched_ids(self):
        for name in ("Boundary", "diff", " "):
            self.case["runs"]["manual"]["findings"] = [name]
            with self.subTest(name=name), self.assertRaises(ValueError):
                score(self.data)
        self.case["labels"]["Boundary"] = dict(prior=False, verdict="tp")
        self.case["runs"]["manual"]["findings"] = ["Boundary"]
        with self.assertRaises(ValueError):
            score(self.data)

    def test_require_blind_pair_and_complete_labels(self):
        run = self.case["runs"]["second"]
        for field, value in (("reader", "a"), ("reader", " B"), ("minutes", True),
                             ("findings", [None]), ("snapshot", "v1")):
            old = run[field]
            run[field] = value
            with self.subTest(field=field), self.assertRaises(ValueError):
                score(self.data)
            run[field] = old
        self.case["labels"]["null"]["change_ref"] = " "
        with self.assertRaises(ValueError):
            score(self.data)
