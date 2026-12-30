import contextlib
import hashlib
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from collections import Counter

import report


class SamplingTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.rows = [json.loads(line) for line in report.CAPTURE.read_bytes().splitlines()]

    def test_same_samples_different_waits(self):
        for name, count, missed in [("long", 1, 0), ("pulse17", 17, 0), ("pulse33", 33, 16)]:
            group = [r for r in self.rows if r["case"] == name]
            self.assertEqual(len(group), 10)
            for row in group:
                stats = report.recount(row)
                self.assertEqual(stats["same17"], 1)
                self.assertEqual(stats["pattern"], 1)
                self.assertEqual(stats["requests"], count)
                self.assertEqual(stats["missed"], missed)
                self.assertEqual(stats["boundary"], 0)
                if name == "pulse33":
                    # Every even-numbered request fits between two positive reads.
                    for k, _, lo, _, _, hi in row["waits"]:
                        if k % 2 == 0:
                            self.assertLess(row["samples"][k // 2][2], lo)
                            self.assertLess(hi, row["samples"][k // 2 + 1][1])

    def test_recount_both_gap_runs(self):
        total = sum((report.recount(row) for row in self.rows if row["case"] == "gaps"), Counter())
        self.assertEqual((total["requests"], total["seen"], total["hits"]), (2400, 1245, 1543))
        self.assertEqual(total["missed"], 1155)
        self.assertEqual(total["missed_ns"], 4568784100)
        self.assertLess(total["lower"], total["hits"] * report.PERIOD)
        self.assertGreater(total["upper"], total["hits"] * report.PERIOD)
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            report.report(self.rows)
        self.assertIn("16 paired blocks", output.getvalue())
        self.assertIn("48 paired blocks", output.getvalue())

    def test_split_wait_and_repeated_hits(self):
        code = 3 << 24
        trial = dict(case="long", run="aligned", slots=17, attempts=1, requests=1,
                     waits=[[1, code, 1, 2, 8, 9], [1, code, 12, 13, 19, 20]],
                     samples=[[1, 3, 4, code], [2, 10, 11, 0], [3, 16, 17, code]])
        result = report.recount(trial)
        self.assertEqual((result["segments"], result["seen"], result["hits"]), (2, 1, 2))
        self.assertEqual((result["lower"], result["upper"]), (12, 16))
        self.assertEqual(result["skipped"], 16)
        self.assertFalse(result["same17"])
        with self.assertRaisesRegex(ValueError, "ambiguous"):
            report.recount(dict(trial, samples=[[1, 8, 14, code]]))
        with self.assertRaisesRegex(ValueError, "Negative"):
            report.recount(dict(trial, samples=[[1, 3, 4, 0]]))
        with self.assertRaisesRegex(ValueError, "Missing request"):
            report.recount(dict(trial, waits=[]))

    def test_stock_does_not_infer_missing_waits(self):
        trial = dict(run="stock", case="long", attempts=1, slots=17, holders=["42"],
                     samples=[[i, 2*i, 2*i+1, 1 <= i <= 17, "42" if i == 1 else ""]
                              for i in range(19)])
        result = report.recount(trial)
        self.assertEqual((result["seen"], result["mismatch"]), (1, 16))
        self.assertEqual(result["pattern"], 0)
        self.assertNotIn("missed", result)
        with self.assertRaisesRegex(ValueError, "Unknown holder"):
            report.recount(dict(trial, holders=["99"]))
        trial["samples"].pop(9)
        self.assertFalse(report.recount(trial)["same17"])

    def test_stock_checks_which_holders_were_seen(self):
        holders = [str(100 + i) for i in range(33)]
        samples = [[0, 0, 1, False, ""]]
        samples += [[i, 2*i, 2*i+1, True, holders[2*i-2]] for i in range(1, 18)]
        samples.append([18, 36, 37, False, ""])
        trial = dict(run="stock", case="pulse33", attempts=33, slots=17,
                     holders=holders, samples=samples)
        self.assertEqual(report.recount(trial)["pattern"], 1)
        samples[2][-1] = holders[1]
        result = report.recount(trial)
        self.assertEqual((result["seen"], result["same17"], result["pattern"]), (17, 1, 0))

    def test_grid_phase_and_quiet_run(self):
        rows = [dict(run="stock", case=case, attempts=n, slots=17, phase=0,
                     holders=[str(i+1) for i in range(n)],
                     samples=[[i, 2*i, 2*i+1, False, ""] for i in range(19)])
                for case, n in report.GRID.items() for _ in range(5)]
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            report.grid(rows, True)
        self.assertIn("at +0 ms", output.getvalue())
        self.assertNotIn("target patterns", output.getvalue())
        rows[0]["phase"] = 10_000_000
        with self.assertRaisesRegex(ValueError, "mixed grid phase"):
            report.grid(rows, True)

    def test_missing_and_repeated_data(self):
        with self.assertRaisesRegex(ValueError, "Incomplete grid"):
            report.report([row for row in self.rows if row["run"] != "aligned" or row["trial"] < 40])
        with self.assertRaisesRegex(ValueError, "trial number"):
            report.report(self.rows + self.rows)
        with self.assertRaisesRegex(ValueError, "cost block"):
            report.cost([dict(block=1, case="cost", elapsed={})], 0)

    def test_sidecar_is_bound_to_workload_log(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "stock"
            path.mkdir()
            rows = path / "observations.jsonl"
            rows.write_bytes(b'{"run":"stock","attempts":2}\n')
            sha = hashlib.sha256(rows.read_bytes()).hexdigest()
            log = f"OBSERVATIONS_SHA256 {sha} trials 1 updates 4\n".encode()
            with tarfile.open(path / "run.tar.gz", "w:gz") as archive:
                item = tarfile.TarInfo("stock/workload.log")
                item.size = len(log)
                archive.addfile(item, io.BytesIO(log))
            self.assertEqual(len(report.read_run(path)), 1)
            rows.write_bytes(rows.read_bytes().replace(b"2", b"3"))
            with self.assertRaisesRegex(ValueError, "receipt mismatch"):
                report.read_run(path)
