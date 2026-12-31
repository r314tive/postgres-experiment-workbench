# Post-v0.2 execution roadmap

This roadmap tracks the `v0.2.7` candidate through the v1 product gate. A
milestone closes only when its artifact, verifier, failure paths, portability
checks, and supported claim all exist for one candidate.

The v1 workflow starts with a migration under review. The author supplies
trusted SQL, a small synthetic fixture and explicit expectations. A reviewer
should be able to explain a failure and repeat it without the author.
The [development queue](#development-queue) defines the remaining product work.

```text
question -> immutable protocol -> disposable test runtime -> execution
         -> raw evidence -> independent verification -> conclusion for the recorded conditions
```

The project is not a production database operator, universal tuning advisor,
TPC implementation, public leaderboard, or recovery-assurance engine.
Provider-backed restore and recovery evidence belongs to `pgdrill`.

## Work streams and dependencies

```text
Correctness -> Concurrency -> Cost -> independent rehearsal
    + M0 publication + M1 verified evidence + external adoption -> M9 v1 gate

M2 method + M3 metric/noise contract + M4 collector contracts
                              -> qualified performance claims
                              -> M8 trusted execution

M5 build subjects     M6 correctness/descriptive packs     M7 pgdrill lineage
                      independently bounded development
```

Milestone numbers identify technical work streams, not delivery order.
A consumer must have the specific artifact,
verifier, and safety contracts it uses. For example, design consumption requires
the M2.2 design contract, and a measurement-grade collector needs its overhead
evidence; neither dependency makes pending Linux acceptance a stop on offline
development. M5, M6, and M7 can advance through their own local correctness and
integrity gates. Performance claims still require the applicable method and
measurement acceptance gates. M8 keeps its explicit prerequisites below.

Development and external acceptance have separate queues. Release evidence
always names one full commit. Changing the release branch creates a new
candidate and requires its candidate gates to run again; a branch name is not
a commit binding. Do not reuse a parent commit's qualification for a changed
candidate.

## Milestone map

| Milestone | Product outcome | Exit criterion |
| --- | --- | --- |
| M0 | Published and independently verified `v0.2.7` | Candidate passes every draft/public release gate; adoption gates remain open |
| M1 | Evidence control plane | One CLI derives `GO`/`NO-GO` from verified records tied to one candidate and produces a relocatable bundle |
| M2 | Statistically qualified benchmark method | A/A calibration and immutable study design precede any A/B decision |
| M3 | Measurement-grade metric and noise contract | Warm-up, dataset identity, continuous noise, outcome budgets, and tail metrics verify independently |
| M4 | Version-aware collector platform | Every collector has an availability, reset, coverage, privacy, and measured-overhead contract |
| M5 | PostgreSQL build subjects | A/B arms bind verified source/build/install capsules, not only seven executable bytes |
| M6 | Workload and topology depth | New packs close correctness, lifecycle, applicability, and evidence gates before performance claims |
| M7 | pgdrill end-to-end lineage | A workbench baseline is consumed and revalidated only inside an isolated recovered target |
| M8 | Portable trusted execution | Signed job/result capsules run on a single-use worker before any scheduler or Kubernetes control plane |
| M9 | v1 product gate | Verified change rehearsal, published immutable candidate, independent adoption and zero open critical integrity findings |

Current state:

- M1.1 semantic verification and status derivation are implemented.
- M1.2 candidate initialization, typed gate adapters, preventive-control
  attachment, and independent verification are implemented.
- M1.3 readers for critical reviews and adoption pilots are implemented. No
  external pilot or independently verified remote record has been attached, so
  adoption remains open.
- M1.4 deterministic bundle creation and relocation verification are
  implemented; the tamper/fault/race matrix passes on supported native and
  cross-build paths. The bundle verifies the local revision chain, not the
  referenced external objects.
- M1.5a captures one attached typed gate record from an explicitly allowed
  HTTPS origin, rechecks its digest and semantics, and retains a portable
  unsigned observation. Producer identity, remote retention and nested
  dependencies remain unverified; this does not close M1.5 or permit `GO`.
- Offline `evidence records verify` joins the existing bundle lineage with the
  complete set of directly attached original gate/control records, replaying
  each transition against its predecessor. This closes a local audit gap;
  neither original-record completeness nor consistent metadata authenticates
  the producer or nested evidence.
- M2.1 repository implementation and synthetic contract evidence are complete.
  Acceptance remains pending until native and Docker A/A artifacts and bundles
  both verify after permission-preserving relocation on a qualifying Linux host
  at the same exact full commit SHA.
- M2.2a has an offline versioned method correction: v3 uses the mean of AB/BA
  log contrasts consistently for noise, Student-t planning, and analysis under
  explicit independent-normal/common-variance assumptions. V1 and v2 remain
  verifiable under their original methods. Local numerical, schema, and closure evidence does
  not establish real-host applicability or achieved power.
- M2.3a adds local offline preflight for verified v3 designs and `pg_config`
  study specifications, including versioned applicability and a deterministic
  seeded balanced schedule preview. It does not execute a study, observe
  effective settings, or establish host/model applicability.
- M2.3b adds a local versioned study runner and independent verifier. It binds
  a verified v3 design to fresh seeded executions and a portable evidence
  directory; its mean/Student-t decisions remain model-conditional. Synthetic
  local checks do not establish real-host applicability or achieved power.
- A/B v4 does not consume the M2.2a artifacts. Linux and full
  M2 method acceptance remain pending.

## M0 — publish v0.2.7

Once qualification starts for a full SHA, any change to source,
documentation, or generated release input creates a new candidate and restarts
its gates.

Deliverables:

1. Push the release branch and open a PR.
2. Pass `check` and source `compatibility` on the synthetic merge commit.
3. Merge, then pass both workflows again with `headSha` equal to the merged
   `main` commit.
4. Run two consecutive aggregate candidate gates for that identity.
5. Optionally run the untagged release snapshot for the candidate SHA.
6. Create `v0.2.7` only after the `main` gates pass.
7. Build the protected non-public draft, signatures, attestations, checksums,
   SPDX SBOMs, and release manifest.
8. Independently download and authenticate all draft assets, run all seven
   draft compatibility cells, and run the real protected BenchBase, HammerDB,
   and sysbench adapter cells.
9. Verify tag rules, reviewed bypass actors, and immutable releases; publish as
   the final state-changing command.
10. From a fresh job, authenticate public immutable assets and repeat all seven
    published compatibility cells.

Gate:

- every record binds one version, tag, full commit, pack digest, and asset
  fingerprint;
- a rebuilt or replaced byte creates a different candidate;
- a missing hosted gate leaves the release decision `NO-GO`;
- publication does not imply v1 adoption readiness.

## M1 — evidence control plane and adoption UX

The repository provides typed candidate initialization, attachment, semantic
verification, and a closed local revision bundle. These tools reject records
that do not describe the same candidate; schema validity alone is insufficient.
The remaining assurance gap is independent verification of referenced external
objects and their producers. Real external reviews and adoption pilots are
separate evidence requirements, not work already established by local readers.

### M1.1 Semantic release-index verifier

CLI:

```text
pgworkbench evidence release verify [--json] <index.json>
pgworkbench evidence release status [--json] <index.json>
```

The verifier must:

- reject unknown JSON, duplicate/trailing input, invalid timestamps, malformed
  SemVer/commit/digests, and non-durable evidence references;
- recompute open, failed, and passed gates rather than trust a stored decision;
- require verified tag controls, reviewed bypass actors, and immutable releases
  before `GO`;
- reject `complete`/`go` when any required gate is open or failed;
- return stable sorted reasons and machine-readable status;
- distinguish malformed input from a well-formed `NO-GO` record.

### M1.2 Candidate initialization and gate attachment

CLI:

```text
pgworkbench evidence candidate init --release-manifest ... \
  --asset-inventory ... --output index-r0.json
pgworkbench evidence gate attach --index index-r0.json --gate ... \
  --evidence-file ... --evidence-ref ... --output index-r1.json
pgworkbench evidence controls attach --index index-rN.json \
  --evidence-file ... --evidence-ref ... --output index-rN+1.json
```

Candidate identity comes from the verified release manifest and typed 16-asset
inventory; version, commit, pack identity, and fingerprint are not caller
supplied. Offline initialization proves local byte binding, while GitHub and
Sigstore authenticity remain separate gates. Each attachment rehashes the
downloaded record, stores its durable URI, and writes the next canonical
`index-r<N+1>.json` revision without replacing its predecessor. The local
writer prevents pathname redirection and same-directory collisions. Lineage
detects a copied fork but is not a distributed global-head protocol.

The first adapter accepts only
`pgworkbench.release-external-driver-verification/v1`, emitted after the
read-only workflow verifies the draft, release archive and manifest,
metadata-only provider artifact, and three-driver set. Actions artifacts are
transport, not durable references. Because the CLI does not fetch the URI, the
v3 index records the operator's durability claim, leaves remote authenticity
unverified, and lists a passed record in `unqualified_evidence`; it cannot
produce `GO`. A stronger assurance class requires independent verification of
the remote object, digest, and producer.

### M1.3 Pilot and critical-review readers

Add typed semantic verification for adoption pilots and critical-finding
reviews. Cross-record verification must require the same candidate identity,
two distinct external non-maintainers, and at least one independently verified
authored/modified scenario completed without maintainer shell access.

### M1.4 Closed evidence bundle

```text
pgworkbench evidence bundle create <index.json> <bundle.tar.gz>
pgworkbench evidence bundle verify <extracted-root>
```

The deterministic bundle contains the contiguous `index-r0.json` through
`index-r<N>.json` chain and a
[`release-evidence-bundle.json`](../schemas/release-evidence-bundle-inventory.schema.json)
inventory. It preserves index bytes and durable references but does not import
the referenced objects or claim that `N` is a global head. Verification rejects
missing, extra, transplanted, duplicate, symlinked, mode-drifted, and
digest-changed records after relocation. The detailed contract is in
[`release-evidence.md`](release-evidence.md#closed-evidence-bundle-contract).

Exit gate:

- tamper and relocation matrices pass;
- wrong commit, pack, or fingerprint cannot be attached;
- any open/failed gate deterministically yields `NO-GO`;
- two real pilot records can be ingested without manual semantic exceptions.

### M1.5 Independently authenticated external evidence

State: M1.5a remote-byte observation is locally implemented; full authentication
is not. See [remote evidence observations](release-remote-evidence.md) for
bounded HTTPS capture, exact-byte preservation and offline verification. This
retains the local-only assurance class and its `NO-GO` outcome.

The provider-independent [direct-record closure check](release-record-closure.md)
is also implemented. It checks all original typed gate/control records against
the complete local revision bundle without a new archive format. Its success
does not establish the identity, retention or nested-proof guarantees below.

To close M1.5, define a separate assurance class and typed adapters
that independently verify the referenced remote object's bytes and digest,
producer identity, and durable-retention claim. Keep the existing local-only
class and its `NO-GO` behavior; attaching an operator-supplied URI must not
silently acquire stronger assurance.

This requires implementation and negative-path tests, followed by real
authenticated records for the selected candidate. External pilot participation,
publication approval, and protected-service credentials remain separate
operator-owned acceptance steps. Local M1.1–M1.4 completion does not satisfy
them.

## M2 — benchmark method qualification: A/A before A/B

A known-no-change run checks whether the method reports changes that are not
present in the subject.

### M2.1 A/A protocol and run

State: repository implementation and synthetic contract evidence complete;
acceptance pending. M2.1 closes only after native and Docker A/A artifacts and
bundles both verify after permission-preserving relocation on a qualifying
Linux host at the same exact full commit SHA.

Artifacts:

- `pgworkbench.benchmark-aa-protocol/v1`;
- `pgworkbench.benchmark-aa-run/v1`;
- deterministic A/A bundle inventory.

CLI:

```text
pgworkbench benchmark aa-run ...
pgworkbench benchmark aa-show <run>
pgworkbench benchmark aa-verify <run>
pgworkbench benchmark aa-bundle <run> <archive>
```

A/A uses identical byte/config subjects with the paired schedule and
qualification contract. It reports dispersion, confidence-interval width,
order effect, time trend, and missingness asymmetry. Its conclusion remains
diagnostic and cannot be `improved` or `regressed`.

### M2.2 Immutable study design

State: design v3 and study v2 use the same paired log contrast for noise,
power and inference. Historical design v2 and study v1 retain their original
block-percentage arithmetic for verification. A/B v4 uses the median of the
log contrasts; A/B v3 retains the original pooled block median for replay.
These changes address PGW-001, not the live M2 acceptance gate.

Artifacts:

- `pgworkbench.benchmark-noise-profile/v2`, derived only from verified A/A
  evidence;
- `pgworkbench.benchmark-design/v3`, binding minimum detectable effect,
  practical threshold, conditional confidence/power model, one-sided sigma
  bound, enumerated fixed unit count, mean/Student-t analysis, randomization
  seed, exclusion policy, and stopping rule. Older designs are read-only
  and cannot authorize new studies.
- `pgworkbench.benchmark-design-bundle/v1`, inventorying the immutable design
  and its complete transitive A/A source closure.

The design command estimates a fixed sample size from calibration evidence.
The independent unit, noise SD, target estimand, and analysis are now aligned;
normality, independence, and stable variance must be acknowledged rather than
inferred from a small A/A sample. See [the method](benchmark-design.md).
Execution cannot extend the run after observing results. A calibration run may
design a later study but cannot be reused as an A/B outcome.

The repository provides offline `design-create`, `design-show`,
`design-verify`, and `design-bundle` commands. The independent verifier
re-derives the profile and fixed sample-size plan from the retained A/A closure;
the deterministic bundle verifies after relocation and rejects the declared
content, mode, path, and closure tamper matrix. These are local contract proofs,
not native or Docker M2.1 acceptance evidence and not an A/B result.

### M2.3 Balanced randomized scheduling

M2.3 is split into offline preparation and a separate versioned runtime protocol.
A/B v4 does not consume a benchmark-design artifact or
regenerate a seeded balanced schedule.

#### M2.3a Offline study preflight

The local CLI verifies a complete `benchmark-design/v3` artifact and its
transitive A/A closure, validates both study specifications, checks a versioned
calibration/study applicability projection, and renders a seeded balanced
schedule as text or JSON. See [the offline contract](benchmark-study.md).

The first consumer supports only measurement-class `pgbench` plans with exactly
the `pg_config` subject dimension. Baseline must retain calibration's config
name and bytes; candidate must differ in both. Existing protocol and
comparison-key digests keep their meaning; the new applicability projection
allows only the declared configuration dimension and prospective study count
and threshold differences. Each validated study plan must already have exactly
the design's `2N` trials and `2N` minimum valid trials per arm, and its practical
threshold. Conflicts fail rather than being rewritten. Calibration evidence is
never reused as a study outcome.

The preview reports only `offline-plan-compatible`. It does not reserve an
artifact, start PostgreSQL, qualify a host, or issue a runtime, performance, or
achieved-power verdict. Local closure, compatibility, and independent schedule
tests do not close M2.1 acceptance or the full M2.3 gate.

#### M2.3b Versioned execution and independent verification

The local [execution contract](benchmark-study-execution.md) introduces
`pgworkbench.benchmark-study-protocol/v2` and
`pgworkbench.benchmark-study-run/v2`, produced by `benchmark study-run` and
independently checked by `benchmark study-verify`. The protocol binds the
verified v3 design, method, applicability, frozen subject inputs, exact unit
count, regenerated schedule, and calibration-bound qualification policy.
The self-contained study directory retains the full calibration and fresh
outcome closures, attempt journal, qualification bookends, result, and summary.
It verifies after permission-preserving relocation without the producer's
checkout. `benchmark study-bundle` packages that entire closure with a closed
inventory; `study-verify --bundle` verifies the extracted outer root.

Every complete unit still contains both orders. Execution follows the seeded,
balanced orientation instead of the permanently fixed `AB,BA` unit sequence.
Verification regenerates the schedule from its algorithm/version and seed and
groups observed blocks by their actual declared orientation. Missing units
cannot be replaced or dropped to rescue the fixed-size design; all `N` units
are required, and execution cannot extend after observing results.

The analysis uses the v3 mean of paired log contrasts and Student-t interval,
not the A/B v4 log-median/bootstrap method. A qualified complete
study can report only `regressed` or `regression-not-established`; unavailable
or invalid gates leave the decision `inconclusive`. Failure to establish
regression is not no-regression, equivalence, or achieved power. Order and time
trend diagnostics describe recorded patterns without a new significance test
or noise cutoff. Artifact integrity does not establish the acknowledged model.

Local checks cover seeded execution, independent analysis, missing outcomes,
source/subject binding, recorded qualification, tampering, and relocation.
These checks do not close the full M2.3 method gate. Remaining acceptance work
includes real-host behavior under zero effect, secular drift, order effects,
and treatment-dependent missingness, with a predeclared scope and any required
diagnostic decision policy. A/A remains diagnostic-only; diagnostic magnitudes
must not be presented as validated automatic drift detection. Native and
Docker exact-SHA A/A bundle relocation remains the separate M2.1 requirement.

## M3 — stabilization, dataset identity, noise, and metric policy

### M3.1 Stabilization contract

The [native warmup diagnostic](warmup.md) implements a bounded policy for a
fixed select-only workload. It replays the original one-second probes to
verify the first qualifying sequence of windows. Reaching the limit without
that sequence is a valid `inconclusive` result with no measurement.

Still open: bind this policy and the phase boundaries to a versioned trial
design, with a predeclared rule for inconclusive arms. The standalone
diagnostic does not change A/A, A/B or study eligibility.

### M3.2 Dataset-state identity

The [native warmup v2 diagnostic](warmup.md#what-counts-as-the-same-dataset)
retains schema, indexes, extensions, exact row counts and seed invariants
at phase boundaries. It rejects a sample after a dataset change, including
committed write or DDL activity that restores the original snapshot.
V1 archives remain readable without a dataset claim.

Still open: specify expected state and allowed transitions for other
workloads, then bind those rules and their journals to individual study
arms. The fixed, read-only pgbench guard is not a general mutation policy.

### M3.3 Continuous host/noise evidence

The [macOS warmup diagnostic](warmup.md#observe-host-activity-on-macos)
now records host observations by phase with bookends and a bounded recovery
window. It reports cadence gaps, unavailable readings, counter resets and
observed page activity separately; no host result changes TPS eligibility.

Still open for measurement-grade trials:

Before/after host snapshots become bookends around a phase-owned host time
series. Measurement windows require cadence coverage and predeclared limits.
After execution, the runner waits for bounded host recovery before recording
the final bookend so the workload's own residual load is not mislabeled as
external interference.

### M3.4 Metric policy v2

Allow exactly one primary metric and predeclared non-inferiority guardrails.
Add p95/p99 latency and schedule lag, goodput, SLO-success ratio,
failed/skipped/retried ratios, and WAL bytes per successful transaction where
reset evidence is valid. There is no weighted composite score.

`outcome_policy=strict-zero|budgeted` makes an open-loop skipped/late budget an
explicit protocol choice. Quantiles require complete transaction logs, or an
explicit sampling contract that remains descriptive until its estimator is
qualified.

Exit gate:

- dataset state is equivalent across paired arms;
- noise coverage contains every measure window;
- sampled-tail, cadence-gap, transplant, and reset tamper tests fail closed;
- primary and guardrail decisions are recomputed over the same complete units;
- no metric is promoted post hoc.

## M4 — version-aware PostgreSQL and host collectors

Build a collector registry whose entries declare supported PostgreSQL majors,
privilege needs, phase window, reset semantics, cadence, raw format, maximum
evidence size, privacy class, and availability behavior.

Initial collectors:

- PostgreSQL: `pg_stat_io`, WAL/checkpointer/bgwriter, waits/locks, and an
  opt-in bounded `pg_stat_statements` projection;
- Linux: process and cgroup-v2 CPU/memory/I/O, PSI, CPU frequency/governor,
  page faults, context switches, and block-I/O counters;
- privileged optional tier: `perf`/eBPF only after an explicit capability and
  privacy contract.

Each PostgreSQL major gets its own tested query shape. In particular, version
changes such as checkpointer statistics or WAL I/O timing cannot be normalized
by silently filling missing fields with zero.

Add `benchmark collector-calibrate`: diagnostic A/A collector-off/on runs must
prove both low sampling duty cycle and bounded workload impact before a
collector is measurement-grade.

Exit gate:

- PostgreSQL 15–19 parser fixtures cover supported shapes;
- unsupported major/OS/privilege produces typed `unavailable` evidence;
- exact measurement-window coverage and reset boundaries rederive from raw
  bytes;
- collector overhead stays below its declared bound.

## M5 — PostgreSQL source-build and patch subjects

The existing `native_toolchain` subject binds seven executable byte sets and
intentionally leaves source/build provenance unattested. Keep it for byte-level
compatibility; introduce a stronger, separate `postgres-build` subject.

Deliverables:

- Go-owned `subject build|inspect|verify|bundle` commands;
- exact repository URL/commit, dirty-state rejection, ordered patch bytes and
  digest, configure arguments, compiler/linker/tool versions, build/test logs,
  installed `bin/lib/share` inventory, and runtime file digests;
- a local self-recorded provenance class and a separately signed protected-CI
  class;
- A/B subject binding to two verified build capsules with one predeclared
  source/build dimension.

Exit gate:

- source, patch, configure, compiler, library, share, or installed-file
  transplant fails verification;
- the exact installed tree is revalidated before and after every arm;
- matching byte identities and server-version mismatch are rejected;
- claims remain limited to the recorded builds and environment, not universal
  patch causality.

## M6 — workload, version, and topology depth

New packs enter as correctness experiments and descriptive operation
benchmarks first. Performance decisions require a separately qualified paired
protocol.

Priority order:

1. autovacuum lifecycle and bloat under controlled churn;
2. temporary spill, parallel query, and JIT with result checksums and retained
   JSON plan evidence outside the measurement window;
3. WAL/checkpoint saturation with version-aware I/O/checkpointer collectors;
4. PgBouncer with separate server, driver, and pooler resource budgets;
5. physical-replication apply/replay and lag evidence;
6. real `pg_upgrade`, distinct from dump/restore;
7. stable-major native/runtime cells derived from real hardware evidence.

Every pack requires deterministic small smoke, terminal failure evidence,
owned cleanup, major-version applicability, a typed result schema, portable
bundle, and a tamper matrix. Podman follows only after Docker contract parity.

## M7 — pgdrill consumer and recovery lineage

The workbench side exports a versioned baseline, reviewed read-only predicate,
and optional signed source-bundle reference. It never receives provider
credentials or executes a restore.

The pgdrill side must:

- import and independently validate the baseline schema;
- revalidate the predicate and execute it only inside the isolated recovered
  target, with a restricted role, read-only transaction, statement timeout,
  and exact one-boolean-row result;
- bind the baseline check to pgdrill's selected backup, restore lifecycle,
  recovery target, probes, cleanup, and report;
- reject benchmark artifacts and any credential or executable content crossing
  the bridge.

End-to-end gate:

```text
workbench state -> backup -> later mutation -> isolated restore
                -> baseline predicate -> pgdrill report -> cleanup
```

The report proves only that recorded drill. Workbench evidence never implies
backup validity, PITR, RPO, RTO, SLA, or universal recoverability.

## M8 — trusted portable execution

Remote execution starts only after local evidence, A/A, noise, and collector
contracts are stable.

Sequence:

1. signed/OCI scenario packs with an explicit SQL-versus-trusted-shell
   capability declaration and trust policy;
2. immutable `benchmark job-create` capsule;
3. single-use `job-execute` worker with a private workspace and owned target;
4. signed result capsule and offline `job-verify`;
5. only then a scheduler, RBAC, and optional disposable Kubernetes/CNPG
   backend.

Baseline and candidate must run fresh on the same qualified worker population.
Results from different host populations are not promoted into a comparison.
No remote option may attach to an arbitrary production database.

## M9 — v1 product gate

v1 requires one immutable candidate with:

- the [change rehearsal acceptance cases](v1-completion-contract.md#required-change-rehearsal)
  below, including independent repeat and negative controls;
- all local, publication, draft/public artifact, compatibility, signature,
  provenance, and durable-evidence gates complete;
- two external pilot users;
- one non-maintainer-authored or modified scenario created without maintainer
  shell access and independently verified from its bundle;
- a signed critical review with no open or accepted critical security,
  data-loss, portability, or evidence-integrity finding;
- documentation and claims inside the assurance boundary.

Features from later milestones are not v1 blockers unless the release advertises
them as supported.

## Permanent exclusions

- no TPC compliance or use of official TPC metric names without the required
  specification and audit;
- no cross-system leaderboard or aggregate performance score;
- no universal tuning recommendation from one recorded environment;
- no production-target execution path;
- no promotion of ordinary series, imports, operation results, or unsigned host
  snapshots into causal decisions;
- no promotion of A/A diagnostics into an equivalence claim, acceptance
  threshold, A/B verdict, or release decision;
- no recovery claim from a workbench baseline;
- no UI, SaaS control plane, or Kubernetes scheduler before evidence and pilot
  demand justifies them.

## Development queue

Use [patch reviews](../research/review-bench/README.md) to find decisions
that a reviewer cannot check from the evidence at hand. An archived review
can expose a missing observation. It cannot establish whether Workbench helped.
For each round:

1. Freeze the inputs and collect independent reviews. Pick one disagreement
   where a wrong answer would change the decision. Check whether the missing
   piece is in the input, the reviewer's reasoning or the tool.
2. Before changing the tool, show the failure on a small example. Include
   a correct variant and one where the observations leave the answer open.
   Reuse a PostgreSQL test if it already distinguishes the cases.
3. On unseen cases compare the same review procedure with and without
   Workbench. Count decisions another reader can reproduce, false confidence
   and total effort, including preparation and replay. Keep a regression
   test for a demonstrated gain. If the change only helps on the example
   that prompted it, record the miss and reconsider the hypothesis.

Human adoption and Linux acceptance remain open. The DBA workflow below
does not depend on automating patch discovery.

One CLI workflow: [review](sql-review.md) → one report and archive →
offline source comparison → inspected replay in a fresh database. Use the
same step identity, runner and verifier throughout. Implement and test
locally on macOS first. The following order is intentional:

1. **Correctness — working baseline, retain as regression tests.** At
   `89e2689`, a reviewer can check exact file bytes, committed state visible
   in a new session and affected rows. Keep the boundary DELETE and the
   backfill that produces the right values but updates rows again. A matching
   source digest is not a passing SQL verdict.
2. **Concurrency — retain both controls.** Exercise one UPDATE against a competing writer.
   Hold the migration transaction open deliberately, start a second session
   and observe the actual blocker from a separate connection. Contrast the
   same row with a different row. Record which session waited, under what
   schedule and how it ended. Release the holder and roll back the probe.
   Use observed events, not sleeps. Bound every wait and clean up on error.
   Report a missed observation as unknown, never as absence of blocking.
   The deliberate hold demonstrates a conflict, not its production duration.
3. **Cost — retain the [two measured examples](sql-review.md#measure-the-change-and-its-retry).** Record elapsed
   time and WAL bytes over a declared window for the migration and its retry
   in an isolated run without the artificial hold. Distinguish statement
   timing, lock wait and cluster-wide WAL scope. Identify background activity,
   units, resets and unsupported values. Do not silently run DML again,
   invent per-statement attribution or extrapolate to production.
4. **Handoff — external author exercise pending.** Follow the
   [review guide](sql-review.md#hand-off-a-change-for-independent-review).
   Give a reviewer a single archive covering the
   declared trials. Lead with the violated expectation, observed evidence,
   limitations and next check. Keep trial identities distinct. Rehearse a
   backfill and a retention cleanup from the guide, then have an external
   author adapt one. Record questions for the author, setup effort and any
   incorrect conclusions. Preserve the reviewer's decision rule before
   showing the answer. Count an offline reread separately from a new
   execution. Test a changed answer, a missing observation and a run
   failure [separately](v1-completion-contract.md#required-change-rehearsal).

**Scope freeze:** no general scheduler, LLM verdict, automatic tuning,
fleet benchmark, replication-lag prediction or additional platform work in
this queue. Preserve existing benchmark and release contracts. Host sampler
calibration, M2–M8 expansion and Linux method qualification are separate
from the three review questions. No performance qualification is implied.
After the handoff, only unmet [candidate gates](v1-completion-contract.md)
and defects in this workflow are on the v1 path.

### Separate technical work

M2.3a offline preparation, M2.3b execution/verification and full study archive
transport now have local repository contracts. [`make try`](try-workbench.md)
exercises a complete isolated correctness run with scoped shutdown and archive
verification. Runs, studies, release index chains and direct record replays
support standalone `--archive` verification without manual extraction.
Neither closes real-host method acceptance. Further study work should be
bounded separately: define any additional diagnostic decision policy and its
independent tests before advertising automatic drift detection.
Do not turn pending Linux evidence into
a reason to keep extending an already declared study or weakening its gate.

M1.5 external-evidence authentication is a separate implementation stream.
M1.5a verifies fetched bytes and retained record semantics, not authorship or
storage enforcement. The next trust step requires explicit producer identities,
storage provider/version/retention guarantees, nested-proof closure, and
freshness/revocation policy; do not invent these identities from a caller's URI.
M5 build provenance, bounded M6 correctness packs, and M7 baseline-consumer
integrity work can also be selected independently when their own inputs are
available. They are not a requirement to finish all M2–M8 before v1.

## External acceptance queue

M2.1 Linux qualification remains pending, not the sole next development task.
Its repository implementation and synthetic contract evidence are complete.
Closing it still requires:

1. relocated verification of one native A/A run and bundle after
   permission-preserving extraction at a different absolute path;
2. the same relocation gate for one isolated Docker A/A run and bundle; and
3. one qualifying Linux host and the same exact full commit SHA for both paths
   and the repository checks.

Until then, M2.1 remains acceptance-pending. The M2.2a v3 method correction,
M2.3a offline preflight, and M2.3b local execution contract do not bypass that
gate. A suitable host must expose
the real clocksource and CPU governor needed by the strict A/A policy; macOS,
Docker Desktop, or fabricated values do not substitute for it. Schedule these
native and Docker checks on the selected final, fully retested commit rather
than treating every intermediate development change as accepted evidence.

Publication and adoption remain separate: run the exact-candidate hosted gates,
attach independently authenticated durable records, complete two external
pilots and the independent review, and close the evidence chain with a
relocated bundle and re-derived decision. Those tasks need the corresponding
implementation, external participation, or approval. M2.1 work does not satisfy
them, and a pending external task does not disable unrelated local development.

## Method references

- PostgreSQL `pgbench`: <https://www.postgresql.org/docs/current/pgbench.html>
- PostgreSQL statistics views: <https://www.postgresql.org/docs/current/monitoring-stats.html>
- PostgreSQL runtime statistics overhead: <https://www.postgresql.org/docs/current/runtime-config-statistics.html>
- BenchBase: <https://github.com/cmu-db/benchbase>
- HammerDB result-comparison boundary: <https://www.hammerdb.com/docs/ch03s04.html>
- Kalibera and Jones, effect-size confidence intervals:
  <https://www.cs.kent.ac.uk/pubs/2012/3233/>
