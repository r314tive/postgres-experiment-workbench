# Checking a known claim

Use `evidence.py` when the mechanism was supplied to the reader. It checks
local files, never runs their contents and never adds to discovery scores.
From the repository root, Python 3.9+ standard library:

    python3 -IB -m unittest discover -s research/review-bench -v

For your own bundle, pass the path of its JSON manifest to
`python3 -IB research/review-bench/evidence.py`. Preserve its
`manifest_sha256` separately. On later readings pass
`--expect-sha256` with that trusted value **as well as** the path. This
detects changed cases, roles, ranges and verdicts. Hashing a replacement
manifest and trusting its own digest would not. A failed check exits nonzero
without publishing partial counts.

## Retrospective

Example shape (replace the digest labels with lowercase SHA-256 of the
complete files). Use a stable, read-only local directory with the JSON at
its root. [The tests](test_evidence.py) build both modes from synthetic data.

```json
{
  "mode": "archive",
  "cases": [{
    "id": "test-v1-page-size",
    "claim": "This fixture separates patch from base at every page size.",
    "prior": {"path": "earlier.txt", "sha256": "EARLIER"},
    "result": {
      "kind": "counterexample", "verdict": "confirmed",
      "observation": {"path": "plans.log", "sha256": "PLANS", "lines": [1, 4]},
      "control": {"path": "plans.log", "sha256": "PLANS", "lines": [5, 8]}
    }
  }]
}
```

In this example the first excerpt could show identical plans at 32 KiB and
the second different plans at 8 KiB for the same base/patch pair. The
decision is about the **counterexample**, not the original claim. An
archive reports `observational_only`: no causal attribution to a tool,
chronological priority, or paired cost comparison.

Use one predeclared question per case. The human adjudicator chooses one
kind and one verdict (`confirmed`, `rejected`, `unresolved`) per submission:

* `strengthening`: a new intervention, control or measurement resolves a
  stated uncertainty about a known effect.
* `counterexample`: a controlled observation contradicts the supplied
  generalization or proposed fix.
* `independent_repeat`: another reader independently executed the check
  and produced new observations. Supply both execution receipts below.
  Reading the same transcript or recomputing its sums is not a PostgreSQL rerun.

Both references are mandatory even for a rejected or unresolved submission.
Preserve the reason, provenance and any dissent with the evidence. A valid
hash proves neither truth, independence nor that a reviewer saw no later
mail. Disagreement stays unresolved. Never sum kinds as a quality score.

## Execution receipts for independent repeats

Only for `independent_repeat`, add two references to `result`, one for
`original_run` and one for `repeat_run`. Each is a whole-file reference
such as `{"path": "repeat.json", "sha256": "REPEAT"}`. In archives also
include the repeating `reader` ID in `result`; in pairs use the arm's
`reader` and record positive `seconds.repeat` (round subsecond work up).
An abstaining peer does not remove the need for the original receipt.

Each receipt is a separate JSON file:

```json
{
  "run_id": "execution-02",
  "reader": "B",
  "input_sha256": "EARLIER",
  "observation": {"path": "02/patch.log", "sha256": "PATCH"},
  "control": {"path": "02/base.log", "sha256": "BASE"}
}
```

Both receipts must name the same complete `prior` file digest, distinct
readers and distinct run IDs. A run can be the starting point for several
repeats, or itself repeat an earlier run. Use the same receipt each time you
refer to it. Do not claim a repeat ID twice or form a cycle. Paths in
receipts are relative to the **manifest directory**. The repeat's reader
and both output references must match the submission. Each execution
needs its own output files across the whole manifest. A repeat cannot use
the other arm's submitted outputs for the same case. Hard links, changing
line numbers or exchanging observation and control do not create a run.
Independent executions may produce identical bytes. Receipts are declarations,
not authentication: copied logs under new names, invented IDs, and earlier
access to answers still require provenance checks outside this script.

## Prospective pairs

Set `mode` to `paired`, add top-level `"arms": ["psql_git", "workbench"]`,
keep `id`, `claim`, `prior` per case and replace its `result` with:

```json
{
  "cutoff": "2026-01-02T00:00:00Z",
  "runs": {
    "psql_git": {
      "reader": "A", "input_sha256": "EARLIER", "sealed": "2026-01-01T10:00:00Z",
      "seconds": {"prepare": 50, "read": 330, "repeat": 10},
      "result": null
    },
    "workbench": {
      "reader": "B", "input_sha256": "EARLIER", "sealed": "2026-01-01T10:12:00Z",
      "seconds": {"prepare": 180, "read": 130, "repeat": 10},
      "result": {
        "kind": "counterexample", "verdict": "confirmed",
        "observation": {"path": "plans.log", "sha256": "PLANS", "lines": [1, 4]},
        "control": {"path": "plans.log", "sha256": "PLANS", "lines": [5, 8]}
      }
    }
  }
}
```

Freeze one complete input manifest as `prior` (no line range): include
the known claim, decision rule, base, patches, available context, evidence
hashes and budget. Verify its referenced inputs separately; the checker
does not follow nested manifests. Give the same input to two different
readers. Record nonnegative integer seconds even for explicit abstentions
(`result: null`). A missing run is not an abstention. Both submissions must
be sealed before the first withheld reply. Use the same timestamp format
as in the [discovery protocol](README.md#prospective-protocol).
Move contaminated cases to a separate archive. The report retains paired
decisions and per-arm stage
costs; a difference between two readers alone does not isolate a tool effect.
The checker does not enforce equal budgets or score correct decisions:
`null` records abstention, and `unresolved` concerns the contribution,
not whether the reader correctly identified insufficient data.

Paths are relative to the JSON directory, with no symlinks or traversal.
Optional line ranges are 1-based inclusive, LF-delimited. Empty, overlapping
or byte-identical excerpts within a single observation/control pair are
rejected. So are duplicate JSON keys, case
IDs, repeated claims on the same prior, and reusing a pair of excerpts in
another case. Readers can inspect the same data within a pair unless
claiming a repeat. Human review still has to detect paraphrases,
edited copies and shared execution history.
