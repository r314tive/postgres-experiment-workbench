# Post-v0.2 execution roadmap

This roadmap tracks the `v0.2.7` candidate through the v1 product gate. A
milestone closes only when its artifact, verifier, failure paths, portability
checks, and supported claim all exist for one candidate.

The product remains a reproducible PostgreSQL experiment and performance
regression laboratory:

```text
question -> immutable protocol -> disposable test runtime -> execution
         -> raw evidence -> independent verification -> conclusion for the recorded conditions
```

The project is not a production database operator, universal tuning advisor,
TPC implementation, public leaderboard, or recovery-assurance engine.
Provider-backed restore and recovery evidence belongs to `pgdrill`.

## Work streams and dependency order

```text
M0 release v0.2.7 ---------------------------> M9 v1 evidence/adoption gate
          |                                      ^
          v                                      |
M1 evidence control plane -> M2 A/A + design -> M3 metric/noise controls
                                                     |
                                                     v
M4 collectors -> M5 source-build subjects -> M6 workloads/topologies
       |                                             |
       +-----------------> M7 pgdrill bridge <-------+
                                                     |
                                                     v
                                             M8 remote execution
```

M0 and later development may proceed in parallel, but release evidence always
names one full commit. Changing the release branch creates a new candidate and
requires its candidate gates to run again; a branch name is not a commit
binding.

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
| M9 | v1 product gate | Published immutable candidate plus independent adoption and zero open critical integrity findings |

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
- M2.1 repository implementation and synthetic contract evidence are complete.
  Acceptance remains pending until native and Docker A/A artifacts and bundles
  both verify after permission-preserving relocation on a qualifying Linux host
  at the same exact full commit SHA.
- M2.2a has an offline versioned method correction: v2 uses the mean of AB/BA
  unit centers consistently for noise, Student-t planning, and analysis under
  explicit independent-normal/common-variance assumptions. V1 remains readable
  as legacy planning-only. Local numerical, schema, and closure evidence does
  not establish real-host applicability or achieved power.
- A/B v3 is unchanged and does not consume the M2.2a artifacts. M2.3 design
  consumption and balanced randomized scheduling are not implemented.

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

The repository already defines release-index, pilot, and critical-review JSON
schemas. The missing product surface is semantic assembly: users currently
copy JSON manually, and schema validity alone cannot prove that all records
describe the same candidate.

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

State: M2.2a offline v2 statistical contract implemented; integration and live
acceptance remain separate. The prior v1 center-noise/block-median mismatch is
not an acceptable basis for a new study. This correction does not close the M2
acceptance gate or alter the existing A/B v3 protocol.

Artifacts:

- `pgworkbench.benchmark-noise-profile/v1`, derived only from verified A/A
  evidence;
- `pgworkbench.benchmark-design/v2`, binding minimum detectable effect,
  practical threshold, conditional confidence/power model, one-sided sigma
  bound, enumerated fixed unit count, mean/Student-t analysis, randomization
  seed, exclusion policy, and stopping rule. Existing v1 designs are read-only
  legacy planning artifacts, not automatically eligible new study contracts.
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

State: not implemented. A/B v3 remains unchanged: it does not consume a
benchmark-design artifact or regenerate a seeded balanced schedule.

Replace the permanently fixed `AB,BA` unit orientation with a predeclared,
seeded, balanced schedule. Every complete unit still contains both orders.
Verification independently regenerates the schedule from its algorithm/version
and seed; editing serialized orders cannot change the study.

Exit gate:

- zero-effect synthetic and live A/A studies remain diagnostic;
- injected secular drift and order effects are detected;
- treatment-dependent missingness closes the decision gate;
- optional stopping and post-hoc schedule/threshold edits fail;
- one native and one Docker A/A bundle verify after relocation.

## M3 — stabilization, dataset identity, noise, and metric policy

### M3.1 Stabilization contract

Add a predeclared warm-up policy with minimum/maximum duration, rolling window,
slope and CV thresholds, and required consecutive stable windows. A run that
never stabilizes is valid but inconclusive; it is not silently measured after a
fixed arbitrary pause.

### M3.2 Dataset-state identity

Before every arm, retain a narrow workload-specific state identity: schema,
indexes/extensions, declared row counts, and invariant query digests. Temporary
mutation followed by restoration remains visible in the phase journal.

### M3.3 Continuous host/noise evidence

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

v1 is an evidence and adoption milestone, not the sum of M2–M8 features. It
requires one immutable candidate with:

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

## Next implementation slice

M2.1 Linux qualification is the active acceptance slice. Its repository
implementation and synthetic contract evidence are already complete. Closing
it still requires:

1. relocated verification of one native A/A run and bundle after
   permission-preserving extraction at a different absolute path;
2. the same relocation gate for one isolated Docker A/A run and bundle; and
3. one qualifying Linux host and the same exact full commit SHA for both paths
   and the repository checks.

Until then, M2.1 remains acceptance-pending. The M2.2a v2 method correction
and its local statistical evidence do not bypass that gate. A/B v3 remains
unchanged; M2.3 design consumption and randomized scheduling have not been
implemented.

M1 release and adoption work remains separate: attach durable real records,
complete two external pilots, add independently authenticated remote-retention
evidence, and close the evidence chain with a relocated bundle and re-derived
decision. M2.1 work does not satisfy those gates.

## Method references

- PostgreSQL `pgbench`: <https://www.postgresql.org/docs/current/pgbench.html>
- PostgreSQL statistics views: <https://www.postgresql.org/docs/current/monitoring-stats.html>
- PostgreSQL runtime statistics overhead: <https://www.postgresql.org/docs/current/runtime-config-statistics.html>
- BenchBase: <https://github.com/cmu-db/benchbase>
- HammerDB result-comparison boundary: <https://www.hammerdb.com/docs/ch03s04.html>
- Kalibera and Jones, effect-size confidence intervals:
  <https://www.cs.kent.ac.uk/pubs/2012/3233/>
