# What did the second reviewer add?

A reviewer notices a linear scan. Another shows that an unrelated ALTER
slows down as cached parents accumulate. Count one mechanism and two
contributions. A test that changes the author's decision matters even if
someone else spotted the loop first.

For an **already supplied claim**, use [the separate evidence check](EVIDENCE.md).
It counts human decisions on evidence and controls, not discoveries.
For a question that might be impossible to answer from the supplied data,
try [one EXPLAIN, two different executors](OBSERVATIONS.md).

## Local replay

From the repository root, Python 3.9+ standard library:

    python3 -IB research/review-bench/score.py research/review-bench/history.tsv
    python3 -IB research/review-bench/score.py research/review-bench/example.json
    python3 -IB -m unittest discover -s research/review-bench -v

[history.tsv](history.tsv) transcribes the History tables at six AutoReviewer
version links, not a new run. There were 27 earlier findings, 12 later
additions and six marked fixed. The human reply at `mailUTC` appears in the
later discussion, not in the earlier one. Exclude the later version from
independent discovery. Version dates are not discovery timestamps. Token
counts include cache reads and repeat per version: never sum across findings.
The history reader checks the version order, context label and repeated
metadata within each thread. It cannot verify when the model first saw
a message. The tests pin the complete transcription, not just its totals.
The JSON is an invented scorer test. Neither file measures reviewer quality.

## Prospective protocol

1. Enrol 30 consecutive eligible series, stratify results by planner,
   executor and other. Freeze base SHA, ordered patch bytes, prior public
   discussion, tool versions, model settings and reference index under one
   manifest digest. Record the first withheld reply as cutoff. If an arm saw
   later context, move the whole comparison to observational history.
   Use timestamps with seconds, at most six fractional digits and a known
   UTC offset, e.g. `2026-01-02T03:00:00+03:00` or `2026-01-02T00:00:00Z`.
   A submission at the cutoff is too late.
2. Compare independent human, automated reviewer, campaign without and with
   prior automated findings. The last is an assisted workflow, not evidence
   of independent discovery. Compare proposal critiques separately. Rotate
   people across arms, never reassign the same series to a reader. Cap at 60
   active minutes and two hours elapsed per arm; predeclare equal compute
   spend limits and rates. Seal submissions before revealing other results.
3. Two blinded readers group by mechanism, triggering condition and consequence.
   Retain conflicting labels as unresolved. Record prior art, base/patched/fixed
   evidence, independent reproduction and stronger evidence separately.
   A supplied digest and timestamp are declarations: check provenance outside
   the scorer. The scorer only reads data.
4. Use example.json as the scoring contract. Give each independent arm a
   distinct reader per series. Use the lowercase SHA-256 of the frozen
   manifest for every snapshot (in the toy example, hash the nine bytes
   `fixture-1`). A second series name cannot make the same snapshot an
   independent replicate. The scorer rejects repeated digests and more than
   60 active minutes per arm. Check elapsed time and compute spend separately.
   Only explicit `prior: false` enters scoring. Use `null` if
   unknown; `prior_unknown` is part of `excluded`. Unique means confirmed in
   exactly one supplied arm, not novel in the literature. Use one ID per
   mechanism and the same verdict for all matching reports. If the second
   reader raised the same issue but could not confirm it, keep that ID in
   both submissions. Record stronger evidence separately. If attribution
   is disputed, leave the finding unresolved. Do not mix in assisted arms.
   Precision excludes unresolved;
   lower_bound counts them against the reviewer. Empty runs are not missing
   runs. Minutes include triage. `change_ref` requires a linked, attributed
   change; this is associated impact, not causal credit.
5. Track replies, reruns, tests, patches and commits separately at 7/30/90
   days. Silence is unknown. Report compute and reader cost separately;
   resample series, not cards. Expand only on replicated additional mechanisms
   or lower total effort without reduced accuracy. Stop on false confidence.

The checker rejects duplicate JSON keys, ambiguous IDs and submissions with
no label. It cannot authenticate reviewers, reconstruct prior knowledge or
tell whether two descriptions refer to one mechanism. Keep the independent
groupings and dissent. A shared ID with a later fix counts once per arm, not
as two upstream changes. Do not add the two arms' impact counts.

## What did Workbench add?

Run two comparisons separately. First vary access to an early automated
review and hold the tools fixed. Then vary access to Workbench and give
both readers the same prior information, including any automated review.
Do not count a supplied diagnosis as a discovery. A new counterexample
to it is a separate contribution.

For the second comparison, freeze the decision rule before handing out
unseen cases. Include an incorrect change, a correct one and a case the
observations cannot settle. Give each reader the same raw observations
and budget. A fresh reader must be able to repeat the decision or explain
what evidence is missing. Count preparation, reading and replay separately.
An extra correct decision at the cost of a new confident error is a reason
to investigate, not to ship.

## What this benchmark covers

| Capability | Today | Next acceptance case |
|---|---|---|
| Thread, patch and version history | Manual snapshot | Import two revisions offline; reject wrong base and future messages |
| Proposal triage and parallel discovery | External | Record independent submissions, model provenance and skipped workers |
| Assessment, severity and deduplication | Manual labels; scorer | Preserve dissent and merge duplicate diagnoses without losing evidence |
| Reproducer and rerun | Workbench rehearsal, not general patch execution | Fail on patch, pass on base and fix, include negative control |
| Persistent finding history | Observational TSV | Reopen a fixed finding on recurrence; distinguish withdrawn and untested |
| Reports and cost | Local counters | Derive summary, per-stage cost and test links from receipts |
| Independent challenge | SQL Handoff | Return changed criterion and first contradiction without granting execution |

These cases are based on observable AutoReviewer output. They say nothing
about how its pipeline works. If a TAP or isolation test already settles
the question, keep that test as the reproducer.
