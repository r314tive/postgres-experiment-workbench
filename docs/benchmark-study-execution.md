# Fixed-design benchmark study execution

`benchmark study-run` consumes a verified `pgworkbench.benchmark-design/v2`
and two prospective `pg_config` specifications. It records a new execution
under `pgworkbench.benchmark-study-protocol/v1` and
`pgworkbench.benchmark-study-run/v1`. The independent `study-verify` command
reconstructs that execution from its retained inputs and evidence.

This page describes the current source candidate. For an installed release,
use the documentation and `--help` shipped with that exact binary; an older
published archive is not assumed to include these commands. Start with the
[correctness quickstart](quickstart.md) if you have not yet selected a pack
and disposable runtime.

The closed JSON schemas cover the [protocol](../schemas/benchmark-study-protocol.schema.json),
[execution journal](../schemas/benchmark-study-execution.schema.json), and
[result](../schemas/benchmark-study-run.schema.json). Schema validation checks
the wire shape; it does not replace full independent evidence verification.
The separate [bundle inventory](../schemas/benchmark-study-bundle.schema.json)
binds the archive's complete extracted tree.

This is the M2.3b local execution contract. It does not change design v2, the
[offline preflight](benchmark-study.md), or [A/B v3](benchmark-ab.md). In
particular, a study uses the design's complete-unit mean and Student-t
interval, not the A/B v3 block-median/bootstrap analysis. A successfully
verified artifact is not external attestation, real-host method qualification,
proof of achieved power, or a release acceptance record.

## Inputs and admission

The runner repeats the full preflight against the design and its transitive
A/A closure. Both study specs must already declare the design's exact `2N`
trials and `2N` minimum valid trials per arm and its practical threshold.
There is no command-line replacement for the count, seed, confidence level,
threshold, method, exclusion policy, or stopping rule. A conflicting spec
fails; the runner does not repair it in memory.

The first execution consumer supports only measurement-class `pgbench` plans
whose allowed subject difference is exactly `pg_config`. It preserves the
[versioned applicability projection](benchmark-study.md#versioned-applicability):
baseline retains the calibrated config name and bytes, candidate differs in
both, and all other bound protocol dimensions agree. The calibration remains
`design-only-not-outcome`. Existing calibration, A/B, or ordinary series cannot
be submitted as fresh study outcomes.

Calibration compatibility follows the literal v2 contract: the exact runtime,
complete qualification policy, storage label, client placement, and compatible
plans remain bound. Native execution additionally requires equality with
calibration's bounded toolchain digest. This is byte identity, not source/build
provenance or proof that all runtime dependencies are unchanged. This version
does not assert equality of observed Docker image identity or stable host class
between calibration and the study. Common calibration/study variance remains
an acknowledged assumption, not a consequence of passing compatibility.
Qualification records remain unsigned observations, not proof of exclusive
ownership or continuous absence of interference.

The input catalog and full verified design/calibration closure are snapshotted
before execution. The protocol binds these inputs, the preflight preview,
method, qualification policy, and schedule. An existing study directory is
not overwritten or reused for a new attempt. Editing an input requires a new
protocol and run identity, not resuming an old artifact with different bytes.

## CLI

```text
pgworkbench benchmark study-preflight [--json] \
  --design <design-id-or-directory> \
  --baseline <benchmark-spec> --candidate <benchmark-spec>

pgworkbench benchmark study-run [--json] \
  --design <design-id-or-directory> \
  --baseline <benchmark-spec> --candidate <benchmark-spec> \
  [--run-id <study-id>] [--runtime docker|native] \
  [--native-bindir <absolute-path>] \
  [complete strict qualification options]

pgworkbench benchmark study-verify [--json] <study-id-or-directory>

pgworkbench benchmark study-bundle [--json] \
  <study-id-or-directory> [output.tar.gz]

pgworkbench benchmark study-verify --bundle [--json] <extracted-bundle-root>
```

This is command syntax, not a ready-to-run calibration policy. Prepare both
prospective specs using the exact count and threshold from `design-show` and
the [preflight guide](benchmark-study.md#cli); its example spec names are
operator-created inputs, not shipped presets. The order is verified A/A
calibration → design v2 → study specs → preflight → execution → verification.
`ab-run` is a different, unchanged protocol and is not the next command for
consuming a v2 design.

Use [preflight](benchmark-study.md#cli) to inspect the prospective schedule
before requesting execution. `study-preflight` itself remains offline and
does not reserve or authorize a runtime. `study-run` is the separate
state-changing command and uses the existing disposable workbench runtime;
it is not a path to attach to an arbitrary production PostgreSQL instance.

The strict policy must include memory and storage headroom, load per CPU,
clocksource, governor, and client placement. Its values must match the retained
calibration contract; permissive replacement gates cannot make an otherwise
ineligible host eligible. Storage-path selection is an execution-time input,
not a portable host-identity assertion. See
[host qualification](benchmark-host-qualification.md) for the bounded meaning
of the observations.

The accepted qualification options are `--strict`, `--storage-path`,
`--storage-label`, `--client-placement`, `--min-logical-cpus`,
`--min-memory-available-pct`, `--min-storage-available-pct`,
`--max-load-1m-per-cpu`, `--required-clocksource`, `--required-governor`,
`--max-temperature-celsius`, and `--required-client-placement`.
`--max-bookend-gap-seconds` fixes the study bookend limit; its default is four
hours. Required policy fields are not filled with illustrative defaults.
Duplicate, unknown, positional, and post-hoc analysis options are rejected.
If `--run-id` is omitted, the runner generates a timestamp-based identity and
still refuses collisions. Runtime/native installation selection follows the
existing CLI runtime configuration.

Study identifiers are at most 173 characters so the longest derived trial
identifier, with suffix `-a-t100` or `-b-t100`, still fits the 180-character
series/trial identity limit.

`study-run` returns success for a finalized `completed` study, including a
`regressed` decision; inspect the decision separately. An incomplete or invalid
study returns nonzero. Persisting `result.json` alone does not make it trusted:
if the producer's final independent verification fails, the command returns
an error and must not render it as a completed result. `study-verify` returns
success for an internally valid
artifact even if its recorded study is incomplete or invalid. These exit codes
separate execution/integrity from the model-conditional regression question.

## Scheduled execution and failure evidence

The runner regenerates
`balanced-unit-orientation-splitmix64-fisher-yates/v1` from the design's seed.
It executes the resulting units in sequence. Every unit contains both an `AB`
and a `BA` block, in the orientation selected for that unit; every block
contains one new baseline and one new candidate execution. Thus `N` units
require `2N` blocks, `2N` trials per arm, and `4N` individual executions.

The `pgworkbench.benchmark-study-execution/v1` journal retains attempted
positions under `fixed-schedule-stop-on-error-no-retry-or-replacement/v1`.
The first execution error stops the remaining schedule.
Surviving evidence is not relabeled to fill a missing position. The verifier
rejects reordered, repeated, transplanted, or extra executions and does not
assume that the first block of every unit was `AB`.

The journal retains each attempt's original callback status. Later series
finalization may invalidate a trial originally reported as passed or failed,
for example because the recorded toolchain changed. Verification checks this
declared transition against retained series evidence; it does not rewrite the earlier callback as
if the producer had originally observed a different status.

Failed or missing observations remain visible. An incomplete unit is excluded
as a whole, but all `N` planned units are required for inference. Exclusion
does not authorize a smaller study, replacement trials, post-observation
extension, or optional stopping. Even a single incomplete unit closes the
decision gate. There is no retry/resume command that appends replacement
outcomes to this fixed design.

The runner preserves a persisted attempt journal and finalizes a terminal result
when normal failure handling can do so. The journal is declared producer
evidence; independent verification checks its consistency with retained
trials, sources, timestamps, and the protocol. It does not externally prove
that an unrecorded attempt never occurred. A process kill, storage failure, or
unrecoverable persistence error can prevent finalization; an unfinished
directory is not silently treated as a completed study.

Native toolchain bytes are checked before and after each attempted trial.
Native cleanup invokes `pg_ctl` only while the selected toolchain still passes
that identity check and a trial was retained. Identity drift stops the study,
closes inference, and records that manual cleanup is required. The runner must
not execute rejected `pg_ctl` bytes just to clean up; known-rejected executable
bytes must not be invoked for version probing either. This is not a guarantee
against a hostile concurrent filesystem replacement between checks and
execution, nor an identity check over dynamic libraries or other uncaptured
dependencies. A pre-trial failure with no retained run also skips cleanup and
records that manual cleanup may be required. An unfinished owned PostgreSQL
runtime must therefore be handled separately; an inconclusive study does not
prove cleanup completed.

## Qualification and effective settings

Before and after host records must independently verify against the complete
predeclared policy, name the same recorded stable host class, bracket the
study, and meet its maximum bookend interval. An unavailable clocksource or
governor cannot be replaced by a platform default or a fabricated value.
Passing bookends mean only `recorded-policy-passed`; they do not establish the
statistical model's assumptions or observe the host continuously.

Each fresh trial retains the bounded effective `pg_settings` source for the
sorted union of configuration names fixed by preflight. Independent
verification reparses those raw bytes and checks their linked run, trial,
protocol, capture time, and prepare-phase evidence. The settings must be stable
within each arm, have no pending restart, and report one server version across
both arms. At least one `setting` and `unit` pair must differ between arms.
Comment-only or effectively equivalent configuration changes cannot produce a
study decision. Config byte inequality alone is not an observed GUC effect.

## Analysis and bounded decisions

Block effects use the declared primary metric and direction:

```text
higher-is-better: 100 * (candidate / baseline - 1)
lower-is-better:  100 * (1 - candidate / baseline)
unit_center = (AB_effect_pct + BA_effect_pct) / 2
```

Positive effects mean improvement, negative effects mean regression. The
independent observations are complete unit centers, not individual
transactions, trials, or blocks. The verifier groups each unit's effects by
its actual declared `AB` and `BA` orders and computes the existing v2 analysis:

```text
ci = mean(unit_centers) +/- t_quantile((1+confidence)/2, N-1)
     * sample_sd(unit_centers) / sqrt(N)
regression criterion: ci.upper < -practical_regression_threshold_pct
```

The interval and decision are conditional on the acknowledged independent
normal unit-center model and its calibration/study assumptions. A zero or
unrepresentable observed sample SD fails closed. A planned power target is
not a measured achieved-power result; source and host checks cannot establish
independence, normality, or common variance.

The terminal decision vocabulary is deliberately narrower than A/B v3:

| Evidence and interval | Decision | Meaning |
| --- | --- | --- |
| Every execution, identity, qualification, settings, and fixed-size analysis gate passes; `ci.upper < -T` | `regressed` | The model-conditional regression criterion is met for this metric and threshold |
| All gates pass; `ci.upper >= -T` | `regression-not-established` | This study did not establish the declared regression; absence of regression is not established |
| Any required gate is unavailable, incomplete, or invalid | `inconclusive` | No model-conditional performance decision is available |

Execution status and statistical decision are separate. `completed` means all
required gates and the fixed-size analysis completed, not that the candidate
was faster or acceptable; a completed study can be `regressed`. `incomplete`
and `invalid` cannot acquire a performance decision. No study result is
`improved`, `no-regression`, `equivalent-within-threshold`, or a release
`GO`/`NO-GO`.

Order contrasts, time trends, and missingness are descriptive diagnostics.
They expose recorded patterns but have no additional significance test or
invented noise cutoff in this version. Their presence or a small value does
not prove the absence of drift, carryover, dependence, or treatment-dependent
missingness. Missing required outcomes already close inference regardless of
whether a diagnostic looks symmetric.

The diagnostics record `version=1.0.0` and
`scope=descriptive-not-model-validation`:

| Field | Computation | Unit |
| --- | --- | --- |
| `order_effect_pct` | Median complete `AB` block effect minus median complete `BA` block effect | Percentage points |
| `time_trend_pct_per_block` | Least-squares slope of raw block centers against original chronological block number, divided by the median raw center and multiplied by 100 | Relative percent per block |
| `unit_trend_pct_per_unit` | Least-squares slope of complete unit-center effects against original unit index | Percentage points per unit |

A raw block center is the midpoint of baseline and candidate metric values;
it is not the normalized treatment effect. An unavailable estimate is omitted,
not serialized as an observed zero. Missingness counts and rates retain arm,
first/second position, both-missing, and `AB`/`BA` distinctions over the fixed
planned block population. A failed trial's incidental metric is not an
eligible observation. The `complete` diagnostics status indicates calculable
descriptive fields over complete units, not that model assumptions passed a
test. The nested analysis similarly uses `complete`/`invalid`, distinct from
the top-level study's `completed`/`incomplete`/`invalid` execution status.

## Self-contained artifact and independent verification

The complete study directory is the portable unit:

```text
runs/benchmark-study/<study-id>/
├── protocol.json
├── execution.json
├── inputs/                  frozen prospective catalog sources
├── evidence/                full design/calibration and fresh outcome closure
├── qualification/
│   ├── before.json
│   └── after.json
├── result.json
└── summary.md
```

Copied evidence is normalized to `0644` files and `0755` directories. The exact
source inventory binds paths, file bytes, and these modes. Verification
uses the frozen catalog under `inputs/` and the retained closure under
`evidence/`, not the current checkout's catalog or the producer's previous
absolute paths. Copy the entire directory with modes preserved and run
`study-verify` on the copied directory. Copying only `result.json`, only the
two arm series, or only the design does not preserve the study contract.

### Portable archive

`study-bundle` independently verifies the finalized source study and packages
the full directory, not just its result. With no output argument, its archive
is written beside the resolved study directory as `<study-directory>.tar.gz`.
Use an explicit output outside the study tree when you want a different path:

```bash
pgworkbench benchmark study-bundle \
  read-only-study-run generated/benchmark-study.tar.gz
pgworkbench benchmark study-verify --archive generated/benchmark-study.tar.gz
```

Direct verification works with the standalone binary outside the original
pack. It checks the required inventory and replays the study verifier. See
[archive limits](quickstart.md#4-inspect-the-result-and-export-evidence).
With `--json`, read `valid` separately from the study's `status` and `decision`.

For that study ID the extracted layout is:

```text
pgworkbench-benchmark-study-read-only-study-run/
├── benchmark-study-bundle.json
└── runs/
    └── benchmark-study/
        └── read-only-study-run/   complete self-contained study directory
```

For an archive you created or trust enough to extract, use a fresh directory
and preserve the archived `0644` file and `0755` directory modes:

```bash
study_verify_dir="$(mktemp -d)"
tar -xpzf generated/benchmark-study.tar.gz -C "$study_verify_dir"
pgworkbench benchmark study-verify --bundle \
  "$study_verify_dir/pgworkbench-benchmark-study-read-only-study-run"
```

`--bundle` takes the outer archive root, not its nested study directory. It
requires the bundle inventory and independently checks the complete retained
study. Ordinary `study-verify` takes the study directory or ID; it is not a
substitute for required-inventory bundle verification. The archive and its
verified extracted tree require no producer checkout or PostgreSQL execution.
An internally valid finalized `incomplete` or `invalid` study can be bundled
without changing that status or its `inconclusive` decision; an unfinished
reservation cannot be promoted into a finalized study by packaging it.

Archive creation first builds and verifies private staged bytes, then streams
them into an exclusively published destination outside the original study.
Existing archives are not replaced. A normal result reports
`publication_status=confirmed`. A failure after publication reports
`publication_status=committed-unconfirmed` and exits nonzero, retaining the
requested output and expected digest but not promising that the path still
identifies the published inode. Inspect that exact destination before retrying;
do not remove it blindly. These checks do not turn an untrusted filesystem or
unsigned archive into authenticated evidence.

Independent verification reopens the protocol, all input snapshots, design and
calibration evidence, fresh series and linked runs, raw effective settings,
qualification records, and journal. It rebuilds applicability and the seeded
schedule, enforces the exact fresh population and execution prefix, recomputes
block effects, units, diagnostics, Student-t analysis, status, decision,
digests, and summary. Stored derived fields are assertions to compare, not
authority to trust. Missing, added, changed, non-regular, redirected, or
mode-drifted retained sources fail the inventory contract.

Successful verification means the recorded artifact satisfies its closed
contract. It is not necessarily a completed study or a favorable result, and
it does not authenticate the producer. Rewriting an entire unsigned evidence
tree and recomputing its digests creates a different identity; independent
authorship assurance needs a trusted external digest or signature.

## Cleanup and failed attempts

The study records its cleanup outcome; an `inconclusive` result alone does not
show whether an owned runtime is still running. Keep the evidence and inspect
its journal, error, and cleanup information before acting. For normal cleanup
with unchanged trusted native tools or the same Docker project, use the
[pack-specific runtime commands](quickstart.md#5-stop-only-this-runtime) from
the pack that ran the study, with the original environment and backend.

If native toolchain identity was rejected, do not run the ordinary helper with
those rejected executables, including `pg_ctl` just to stop the server. The
recorded manual-cleanup requirement needs operator inspection of the exact
owned process and trusted installation. Do not delete its data directory,
silence the error, or use a global stop/prune command as a substitute for that
inspection. A failed fixed-design study cannot be resumed or extended with
replacement observations; a new attempt needs a new identity.

## Acceptance boundary

Local synthetic execution, failure, schedule, statistical, tamper, and
relocation tests exercise this repository contract. They are not real
PostgreSQL measurement evidence. M2.1 remains pending until native and Docker
A/A artifacts and bundles both verify after permission-preserving relocation
on a qualifying Linux host at the same exact final full commit SHA. Full M2
method acceptance, real study applicability, publication, and external adoption
remain separate gates. Development of this local protocol does not waive any
of them.
