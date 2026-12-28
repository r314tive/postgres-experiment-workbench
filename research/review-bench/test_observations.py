import copy
import csv
import json
import tempfile
import unittest
from pathlib import Path

from evidence import digest
from observations import evaluate


class ParallelAppendTests(unittest.TestCase):
    def test_same_plan_different_executor(self):
        root = Path(__file__).parent / "parallel-append"
        result = evaluate(root / "manifest.json",
                          "4d3934dd4b0c760063b888f74839bad15a63e9545890be3c73c9af959a2a9600")
        plan = json.loads((root / "plan.json").read_bytes())[0]["Plan"]
        gather = plan["Plans"][0]
        self.assertEqual((gather["Node Type"], gather["Actual Loops"], gather["Workers Launched"],
                          gather["Single Copy"]), ("Gather", 1, 2, False))
        append = gather["Plans"][0]["Plans"][0]
        self.assertEqual((append["Node Type"], append["Parallel Aware"]), ("Append", True))
        scan = append["Plans"][1]
        self.assertEqual((scan["Relation Name"], scan["Parent Relationship"], scan["Node Type"],
                          scan["Parallel Aware"]), ("part1", "Member", "Seq Scan", False))
        self.assertEqual((scan["Actual Loops"], scan["Actual Rows"], scan["Workers"]), (1, 320, []))

        observed = {}
        for run, role in (("w1", "worker"), ("w2", "leader")):
            with (root / (run + ".csv")).open(newline="") as trace:
                self.assertEqual(list(csv.reader(trace)), [["key", "executor"]] +
                                 [[str(i), role] for i in range(1, 321)])
            observed[run + "-brief"] = "yes" if role == "worker" else "no"
        self.assertEqual((result["targets"], result["distinct_inputs"]), (2, 1))
        self.assertEqual(result["collisions"], [dict(sha256=digest((root / "plan.json").read_bytes()),
                                                     target="1.1.1.1.2", runs=observed)])
        self.assertEqual(result["counts"]["workbench"]["necessary_abstention"], 1)
        for rule in ("any_launch", "empty_array"):
            self.assertEqual(result["counts"][rule]["false_certainty"], 1)


class ObservationTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.path = self.root / "case.json"
        plan = self.file("plan", '[{"Plan":{"Node Type":"Gather","Plans":[{"Node Type":"Seq Scan"}]}}]')
        self.a = dict(id="r1", input=plan, trace=self.file("log1", "leader"),
                      targets={"1.1": dict(observed="no", answers=dict(
                          baseline="yes", stronger="unknown", candidate="unknown"))})
        self.b = copy.deepcopy(self.a)
        self.b.update(id="r2", trace=self.file("log2", "worker"))
        self.b["targets"]["1.1"]["observed"] = "yes"
        self.data = dict(question="Did a worker execute this node?",
                         arms=["baseline", "stronger", "candidate"], runs=[self.a, self.b])

    def file(self, name, content):
        (self.root / name).write_bytes(content.encode())
        return dict(path=name, sha256=digest(content.encode()))

    def run_case(self, expected=None):
        self.path.write_text(json.dumps(self.data))
        return evaluate(self.path, expected)

    def test_conflict_is_a_witness_not_a_bad_fixture(self):
        result = self.run_case()
        self.assertEqual((result["targets"], result["distinct_inputs"]), (2, 1))
        self.assertEqual(result["collisions"][0]["runs"], {"r1": "no", "r2": "yes"})
        self.assertEqual(result["counts"]["baseline"]["false_certainty"], 1)
        self.assertEqual(result["counts"]["candidate"]["necessary_abstention"], 1)
        for arm in self.data["arms"]:
            self.assertEqual(sum(result["counts"][arm].values()), 1)
        self.data["runs"].reverse()
        self.assertEqual(self.run_case()["collisions"], result["collisions"])

    def test_compare_every_control_and_count_errors_separately(self):
        self.b["input"] = self.file("plan2", '[{"Plan":{"Node Type":"Gather","Plans":[{"Node Type":"Index Scan"}]}}]')
        self.a["targets"]["1.1"]["answers"].update(stronger="no")
        self.b["targets"]["1.1"]["answers"].update(stronger="unknown", candidate="yes")
        result = self.run_case()
        self.assertEqual(result["coverage_vs"]["baseline"], dict(gained=0, lost=0))
        self.assertEqual(result["coverage_vs"]["stronger"], dict(gained=1, lost=1))
        self.assertEqual(result["counts"]["baseline"]["wrong"], 1)
        self.assertEqual(result["counts"]["candidate"]["agrees"], 1)
        self.assertEqual(result["counts"]["candidate"]["abstained"], 1)

    def test_unresolved_is_neither_a_negative_nor_a_collision(self):
        self.a["targets"]["1.1"]["observed"] = "unresolved"
        result = self.run_case()
        self.assertEqual(result["unresolved"], 1)
        self.assertEqual(result["collisions"], [])
        self.assertEqual(result["counts"]["baseline"]["agrees"], 1)
        self.b["targets"]["1.1"]["observed"] = "unresolved"
        self.assertEqual(self.run_case()["counts"]["baseline"]["unscored"], 1)

    def test_require_the_same_question_and_complete_decisions(self):
        for mutation in (
            lambda b: b.update(id="R1"),
            lambda b: b.update(trace=self.a["trace"]),
            lambda b: b.update(trace=self.file("copy", "leader")),
            lambda b: b.update(trace=self.a["input"]),
            lambda b: b["targets"].update({"1": b["targets"]["1.1"]}),
            lambda b: b["targets"].update({"1.0": b["targets"].pop("1.1")}),
            lambda b: b["targets"].update({"1.2": b["targets"].pop("1.1")}),
            lambda b: b["targets"]["1.1"]["answers"].update(candidate="yes"),
            lambda b: b["targets"]["1.1"]["answers"].update(candidate="error"),
            lambda b: b["targets"]["1.1"]["answers"].pop("baseline"),
            lambda b: b["targets"]["1.1"].update(observed=None),
            lambda b: b.update(input=self.file("broken", '[{"Plan":1,"Plan":2}]')),
            lambda b: b.update(input=self.file("broken", '[{"Plan":{"Node Type":"Gather","Plans":'
                                               '[{"Node Type":"Scan","Actual Loops":NaN}]}}]')),
        ):
            self.data["runs"][1] = copy.deepcopy(self.b)
            mutation(self.data["runs"][1])
            with self.assertRaises(ValueError):
                self.run_case()

    def test_verify_bytes_and_pinned_run_inventory(self):
        value = self.run_case()["manifest_sha256"]
        self.data["runs"].pop()
        with self.assertRaisesRegex(ValueError, "manifest SHA"):
            self.run_case(value)
        (self.root / "log1").write_text("different")
        with self.assertRaisesRegex(ValueError, "SHA-256 mismatch"):
            self.run_case()
