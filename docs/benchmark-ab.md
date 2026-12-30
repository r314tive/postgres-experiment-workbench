# Counterbalanced A/B benchmark protocol

New runs implement the `pgworkbench.benchmark-ab-protocol/v4`
and `pgworkbench.benchmark-ab-run/v4` contracts. The purpose is narrow: decide
whether a predeclared PostgreSQL subject change has a practically important
effect under one recorded protocol. It is not a general benchmark leaderboard,
capacity promise, TPC result, host-ownership proof, or remote attestation.

Ordinary `benchmark compare` is descriptive. Its two series are scheduled
independently, so it cannot separate subject effect from time-ordered host
drift. Qualification labels, command-line switches, and post-hoc metadata do
not turn that path into a performance verdict. A decision requires an explicit
versioned execution protocol: the A/B v4 runner described here or the separate
[fixed-design study runner](benchmark-study-execution.md). Their methods,
evidence contracts, and decision vocabularies are not interchangeable.

## Design in one picture

One inference unit contains both orders:

```text
before qualification bookend

unit 1:  block AB: baseline -> candidate
         block BA: candidate -> baseline
unit 2:  block AB: baseline -> candidate
         block BA: candidate -> baseline
...
unit N:  block AB: baseline -> candidate
         block BA: candidate -> baseline

after qualification bookend
```

The protocol serializes the complete order before execution. `AB` and `BA` are
not labels applied after results are known. Every block contains one fresh
baseline execution and one fresh candidate execution produced under the same
comparison key, runtime, primary metric, direction, and fixed analysis policy.
Those executions become distinct trials in the two role-specific series. A
complete unit is the smallest independent observation used by the paired
bootstrap; transactions, trials inside a series, and the two blocks inside one
unit are not additional independent units.

## Immutable protocol

[`benchmark-ab-protocol-v4.schema.json`](../schemas/benchmark-ab-protocol-v4.schema.json)
defines the closed protocol document. It binds:

- scheduler and run identity;
- one runtime and two explicit subject descriptors;
- the shared benchmark comparison-key digest;
- planned block count, minimum complete valid units, and the exact `AB`/`BA`
  order of every block;
- primary-metric direction and practical regression threshold;
- paired-analysis method, confidence level, bootstrap resample count, and seed;
- the complete host-qualification policy, a non-sensitive storage label,
  declared client placement, and maximum before/after bookend gap;
- the sorted union of PostgreSQL settings actually assigned by the two
  snapshotted configuration files, the fixed raw-evidence path, and the exact
  effective-settings parser version; and
- a deterministic content digest.

The storage path supplied to host inspection is an execution-time input. It is
never serialized into the protocol or run artifact. The storage label identifies
the recorded measurement class without leaking a username, mount path, or
temporary directory. Likewise, variant descriptors contain portable references
and digests, not credentials or arbitrary shell parameters.

Protocol fields are fixed before the first qualification bookend. Changing an
order, threshold, minimum population, seed, qualification gate, subject input,
or comparison key creates a different protocol digest and requires a new run.
There is no optional stopping rule.

The benchmark comparison identity also fixes cache/reset declarations, the v1
collector set and interval, collector-overhead mode, client placement, and
resource-budget declarations. Both `ab-run` and the independent artifact
verifier require the declared client placement to equal the strict
before/after qualification gate. The other declarations remain
operator-recorded conditions. They do not establish a cold cache, perform an
operator-managed statistics reset, attest a calibration, or enforce CPU/memory
limits.

## Execution and retained evidence

The counterbalanced scheduler executes one block at a time and never reuses an
existing series as if it had been scheduled by this protocol. The baseline and candidate
observations accumulate in two ordinary immutable benchmark-series artifacts.
Each block records its declared order and points both executions to the exact
trial and linked experiment run in the corresponding series. The A/B result
binds both series references, result digests, and run IDs once at top level. A
block is valid only when both series verify, their trial populations are
distinct, the roles match the predeclared order, and every comparison-identity
field matches the protocol except the explicitly allowed subject dimension.

An invalid block stays in the artifact; it is not silently rerun, removed, or
reclassified as an outlier. If orchestration or persistence stops mid-block,
its incomplete zero-, one-, or two-entry execution record is retained, with
each surviving entry keeping its declared schedule position. Only a block with
exactly two valid executions is complete. A counterbalance unit is eligible
only when both its `AB` and `BA` blocks are complete and valid. Incomplete units
remain visible and are excluded as whole clusters. The decision gate requires
at least the predeclared number of complete units and never accepts fewer than
five.

The authoritative run document is defined by
[`benchmark-ab-run-v4.schema.json`](../schemas/benchmark-ab-run-v4.schema.json). It
binds the protocol, all block/series references, both qualification artifacts,
their bounded bookend assessment, the paired analysis, terminal status,
decision, reasons, and its own deterministic digest. Portable references must
remain below the inferred repository or extracted-bundle artifact root;
verification rejects absolute paths,
traversal, symlinks, digest mismatches, duplicate populations, and unlisted or
overlapping series.

## Explicit subjects and effective PostgreSQL settings

A/B accepts exactly one subject dimension. `pg_config` retains the existing
strict path: different configuration names, bytes, and protocol digests are
necessary but not sufficient. `native_toolchain` instead requires the native
runtime, identical benchmark/config protocols, two byte-distinct absolute
bindirs, and identical observed version strings for all seven selected
PostgreSQL tools. The built-in path named `pgbench/source-patch` opts into that bounded
byte-set dimension; its name is not source or patch attestation.

Before artifact reservation, each bindir must contain executable, regular,
non-symlink `postgres`, `initdb`, `pg_ctl`, `pg_isready`, `createdb`, `psql`,
and `pgbench` files. The runner records every byte digest and bounded `--version`
observation, then copies those seven files as non-executable identity snapshots
under `toolchains/<role>/`. These snapshots close verification only over those
seven files; they are not a relocatable or complete PostgreSQL installation.
Adjacent `share`/`lib` content, dynamically loaded or system libraries, build
flags, and other runtime dependencies are not captured or attested. Execution
uses the original installation so its adjacent layout remains available. The
runner revalidates the original seven bytes before and after every arm, removes
duplicate ambient bindir entries, and stops the owned runtime using that arm's
`pg_ctl` before switching. An error on the very last stop or identity check
can leave two complete series but no terminal A/B result. Keep the error:
the series alone do not prove the schedule completed.
Version output never becomes provenance: both
`source_commit` and `build_provenance` remain `unattested`.

Selecting a bindir authorizes the runner to execute all seven selected local
files with `--version` before artifact reservation. Each direct command has a
30-second context deadline, but this inspection is not a sandbox, signature,
build attestation, or complete descendant-process containment mechanism. Use
only trusted local installations. A resulting decision is bounded to the two
selected installations and recorded environment; it cannot attribute an
effect to a particular source patch.

For both dimensions, the protocol derives the sorted union of GUC names assigned
by the exact `postgresql.conf` snapshots. Each linked trial queries only those
rows from `pg_catalog.pg_settings` after PostgreSQL has restarted and retains
the bounded raw TSV at
`artifacts/benchmark/effective-pg-settings.tsv` and embeds a normalized,
digested record in the trial.

Every raw row binds the linked run ID, A/B protocol digest, trial number,
capture timestamp, and `server_version_num`, plus `name`, `setting`, `unit`,
`source`, `pending_restart`, and `context`. The capture must fall inside the
linked prepare phase and binds that phase journal's digest. Verification opens
the regular non-symlink raw file again, checks its digest and exact row set, and
independently re-parses it; stored normalized JSON is never authority by
itself.

The decision gate requires identical effective rows within each arm, one
observed `server_version_num` across both arms, and every `pending_restart`
value to be false. `pg_config` also requires at least one differing
`setting`+`unit` pair, so a comment-only or PostgreSQL-normalized equivalent
config stays inconclusive. `native_toolchain` does not require an unrelated
GUC difference. Missing, transplanted, extra, or tampered rows are invalid;
within-arm drift, a cross-arm server-version mismatch, or pending restart is
inconclusive.

The collector never dumps all settings. It records only protocol-named rows,
and refuses names likely to contain credentials, connection strings, secrets,
tokens, passphrases, or executable command text. This reduces disclosure risk;
it is not a general secret scanner or proof that arbitrary extension GUC values
are harmless.

## Qualification bookends

The runner records one host-qualification artifact immediately before the
scheduled blocks and another immediately after them. Both must independently
verify, have `verdict=qualified`, use the exact complete protocol policy, name
the declared storage label and client placement, and project to the same stable
recorded host class. The elapsed bookend interval must not exceed
`max_bookend_gap_seconds`.

These artifacts are unsigned operator records. Their hashes protect
recorded-content integrity; physical host identity, exclusive ownership,
current state, collection provenance, and interference between samples remain
outside the evidence. `recorded-policy-passed` means that both records passed
the fixed policy. The A/B verdict is bounded to those observations and the
enclosed run.

A policy is complete for the decision gate only when strict mode and all of
the following gates are fixed: minimum memory headroom, minimum storage
headroom, maximum load per CPU, required clocksource, required CPU governor,
and required client placement. Additional recorded gates may make the policy
stricter. Missing, unavailable, changed, or failed required observations close
the performance-decision gate.

An unavailable platform observation fails its strict gate. A macOS or Linux
host that cannot report the required clocksource, governor, placement, or
headroom remains `inconclusive`; no platform name waives the policy.

## Paired analysis and decisions

For diagnostics, each valid block retains its normalized candidate effect:

```text
higher-is-better: 100 * (candidate / baseline - 1)
lower-is-better:  100 * (1 - candidate / baseline)
```

Positive values mean improvement and negative values mean regression. These
per-order percentages are **not** the observations used for the v4 decision.
For each complete unit, with finite positive baseline (A) and candidate (B)
values, v4 records one natural-log contrast as `unit_effects[].log_ratio`:

```text
z = ((log B_AB - log A_AB) + (log B_BA - log A_BA)) / 2
```

If the true ratio is `m` and the second position multiplies the metric by
`p` in both blocks, the ratios are `m*p` and `m/p`, so `z = log(m)`.
The multiplier may vary between units. Different multipliers in the two
blocks leave a residual of `log(p_AB / p_BA) / 2`. The design cannot rule
out asymmetric carryover, subject-by-position interactions, or arbitrary
time drift.

For example, suppose AB takes 100 then 120 ms and BA takes 100 then
110 ms. Identical builds fit these observations: the second run costs
20% extra in AB and 10% in BA. A slower B also fits: take a common
position multiplier of `sqrt(1.20 * 1.10)`, a B/A ratio of
`sqrt(1.20 / 1.10)` and allow each block its own starting level. The
reported latency effect is −4.45% in either case. Repeating those same
four numbers narrows no uncertainty about **which explanation is true**.
Run identical subjects through the same sequence as a separate A/A
control. A similar offset there would challenge attribution to B; a
quiet control cannot rule out carryover specific to B.

New runs use scheduler `4.1.0`. Like `4.0.0` it binds
`percentile-cluster-bootstrap-of-unit-log-ratio-median`. The estimand is the
population median of the unit log contrasts, mapped back to signed percent.
For each resample, draw as many complete units as observed, with replacement,
and take the median of their `z` values. Compute the two equal-tail percentiles
of these medians. Medians and percentile interpolation use type 7 on the log
scale. Transform the original median and each endpoint with `100 * expm1(z)`
for `higher`, or `-100 * expm1(z)` for `lower`, reversing the endpoints in
the latter case. The result retains exact zero estimates.

Compare on the log scale before converting to percent. Near 100% loss,
very different remaining ratios can round to the same percent. With
`s = 1` for higher and `s = -1` for lower, map each percent boundary
`p = ±T` to `s * 100 * log(1 + s*p/100)` and compare it with `s * 100 * z`.
A boundary requiring a nonpositive ratio is unreachable. Treat a difference
of at most eight floating-point steps toward zero at a nonzero boundary
as equality; report that exact boundary in percent. This rule uses the
recorded floating-point values, not the original decimal strings.

The confidence level is **nominal**. Resampling assumes independent,
identically distributed units; the fixed schedule does not ensure this.
Even for seven i.i.d. continuous unit contrasts, the limiting 95% bootstrap
percentile interval for the median spans the second to sixth ordered
observations. Its coverage is only `1 - 2*(1+7)/2^7 = 87.5%`. More bootstrap
draws reduce simulation noise, not this coverage error. Identical units
produce a point interval, which still enters the A/B decision rule; it does
not establish zero population variance.

For a terminal v4 pass or failure, the text output of `ab-run` and
`ab-show` also checks how the classification changes with a central
order-statistic interval for the population median. Sort the eligible
unit contrasts in positive-is-better order. Use ranks `k` and `n-k+1`,
where `k` is the largest one-based rank satisfying
`2 P(Binomial(n, 1/2) < k) <= 1 - confidence`. This assumes independent,
identically distributed units. Ties can make coverage conservative.
At 95%, five units cannot give a bounded interval by this rule. With
seven units the check includes both extremes. For example, effects of
-4%, 1%, 2%, 3%, 4%, 5%, 6% and a 3% threshold give an inconclusive
cross-check even when the bootstrap reports improvement.

This diagnostic uses the same decision boundaries. It does not change
the protocol, stored verdict, JSON or exit code. Above 4096 units it
reports unavailable to bound exact integer work. It cannot detect
confounding, and `ab-show` still reads an unverified assertion.

Let `[low, high]` be the confidence interval and `T` the non-negative declared
regression threshold. After every execution, identity, population,
qualification, and analysis gate passes, the closed decisions are:

| Condition | Status | Decision |
| --- | --- | --- |
| `high < -T` | `failed` | `regressed` |
| `low > 0` | `passed` | `improved` |
| `low >= -T` and `high <= T` | `passed` | `equivalent-within-threshold` |
| `low >= -T` otherwise | `passed` | `no-regression` |
| interval crosses `-T` | `inconclusive` | `inconclusive` |

`invalid` means the artifact, protocol, execution population, or analysis input
violated a closed contract. `inconclusive` means valid bounded evidence was
insufficient to choose a performance decision. `failed/regressed` describes
the recorded metric and threshold only; it is not proof of a universal
PostgreSQL regression.

### Would a different seed change the decision?

After verification, the text output of `ab-run` and `ab-verify` reports
how often a fresh set of `B` independent bootstrap draws could disagree
with the recorded **analysis**. The units, threshold and confidence level
stay fixed. A status change means a different pass, fail or inconclusive
result. A decision change also counts a different name for a pass.
Neither probability describes the chance of a real regression. The
terminal decision still includes the host, execution and settings gates.
If the host is unqualified, the run stays inconclusive even when the
statistical result hardly ever changes.

For example, four of 15 units can be slower by more than 3%. A resampled
median crosses that threshold if at least eight of 15 draws come from
those four units. Its probability is 2.545%, close to the lower 2.5%
tail at 95% confidence. With 10,000 resamples, 250 or 251 such medians
can put the endpoint on opposite sides. In the
[mixed-latency example](../internal/benchmarkcompare/seed_sensitivity_test.go),
the chance of changing an inconclusive result is about 40.33%. For the
same observations and a recorded improvement, it is about 59.67%. The
reference decision differs, not the distribution of resampled medians.
Inspect the listed unit numbers in `blocks.tsv`. Do not replace the
scheduled seed with one that passes.

For each cut, count the ordered resamples whose median meets it. An
even split uses both middle values and the original log-scale arithmetic.
If the resulting mass is `p`, the count in `B` draws has the
`Binomial(B,p)` distribution. The two ranks bracketing the type-7
endpoint give probability bounds. With odd unit counts, each resampled
median is an observed contrast. If all possible crossing pairs interpolate
to the same side, the two bounds coincide. If either endpoint can change a label,
use bounds on their union, not independence. The percentages are numerical
estimates under uniform resampling, not a census of generator seeds.

This display requires scheduler `4.1.0`, a threshold and an estimate.
It lists at most eight unit numbers per cut. Above 256 eligible units
it reports unavailable to limit the cost of the exact median counts.
It does not run on the unverified input to `ab-show`, change historical
replay, or affect the protocol, JSON, summaries or exit codes.

### Rounding and historical reports

A seed fixes the bootstrap draws, not how the processor rounds each
operation. A single fused multiply-add can change the last bit of an
endpoint. Scheduler `4.1.0` fixes the binary64 operation order for the
unit contrast, type-7 interpolation, percent conversion and log boundaries.
It rounds each product before subtraction or addition, except for explicit
fused operations that recover the errors of the two products in a unit.
The verifier recomputes the entire analysis exactly. The eight-step
decision rule above is not a tolerance for verification.

For `4.0.0` and `3.0.0`, the verifier reads `runtime_arch` from the series
evidence. Both arms must agree. It reproduces historical arm64 contractions
for `arm64` and separate rounding for other writers, as tested on `amd64`.
It never selects a rule by proximity to the reported result. Old reports
do not record compiler options; a custom build with different floating-point
contractions can still fail verification. A reader that only knows `4.0.0`
will reject `4.1.0`.

For example, set all four values in each of five units to 1.1. On arm64,
`4.0.0` could report a latency improvement of about 3.67 × 10⁻¹⁶ percent
from a rounding residual. Replaying that report retains the original
decision. A new analysis gives exactly zero and an interval of [0, 0].

### Reading historical v3 results

`ab-show`, `ab-verify` and bundle verification still support the original
[v3 protocol](../schemas/benchmark-ab-protocol.schema.json) and
[v3 run](../schemas/benchmark-ab-run.schema.json). Scheduler `3.0.0` uses
`percentile-cluster-bootstrap-of-block-median`: resample whole units but
take the median of the pooled block percentages. Replay preserves that
arithmetic, digest and summary. Mixed schema, scheduler or method versions
are rejected.

Verification reproduces the historical decision; it does not correct its
position bias. With equal subjects and 100 then 120 in both orders, the v3
latency estimate is −1.67% (a regression at a 1% threshold). The v4 estimate
is zero. Obtain new evidence under v4 instead of relabeling historical runs.
The decision-free A/A v1 diagnostics keep their original block calculation.

## When the median and average disagree

A passing v4 median can coexist with higher average latency. Suppose each
order has baseline latency 100. In 19 of 27 units B takes 98, while in
eight it takes 118. The typical unit improves by 2%, but the arithmetic
mean of trial latencies increases by 3.93%. These describe different
properties of the same observations.

For a passing v4 result, the text output of `ab-run` and `ab-show` also
reports the signed change between the arithmetic means of the two arms.
Each eligible unit contributes two trial values per arm. Each trial has
equal weight, regardless of transaction count. Positive means better.
An observed loss strictly larger than the declared threshold prints a
warning. Inspect the distribution and the individual blocks before
drawing conclusions about average cost or tail latency.

This comparison is descriptive. It has no separate confidence interval
and cannot establish a population regression. It does not calculate
pooled transaction latency or p99. The stored decision, JSON, versioned
summary and exit status are unchanged. Use `ab-verify` to validate a
stored result before interpreting it.

## Fail-closed decision gate

A performance verdict is possible only when all of these conditions hold:

1. Protocol and run artifacts independently verify and their digests bind.
2. The exact predeclared block order was executed without substituted or
   overlapping series populations.
3. Both plans agree on the minimum valid trial count. At least
   `min_valid_units = max(5, ceil(min_valid_trials / 2))` complete AB/BA
   units are eligible.
4. Every series is measurement-class, passed, mutually comparable, and uses the
   declared runtime, comparison key, metric direction, and allowed subject
   difference.
5. Before and after qualification bookends independently verify, pass the same
   complete policy, match the recorded stable host class, bracket the run, and
   stay within the declared maximum gap.
6. The paired analysis is recomputed from referenced series rather than trusted
   from stored summary fields.
7. Every trial's narrow effective `pg_settings` evidence independently
   re-parses, remains stable within its arm, and has no pending restart.
   Both subjects prove one cross-arm server version; `pg_config` also proves a
   value-and-unit difference, while `native_toolchain` instead proves
   role-bound seven-file executable bytes with matching observed versions for
   all seven tools.

Any missing gate yields `invalid` or `inconclusive`; it never falls back to the
ordinary independent comparison. Smoke runs, Docker/native cross-comparisons,
operator-edited labels, one-sided `A...A then B...B` schedules, post-hoc
thresholds, and unsigned qualification by themselves cannot issue a verdict.

## CLI and artifact layout

The candidate implements the producer, reader, and independent verifier. The
runner accepts either two `pg_config`-differing specs or one identical
`native_toolchain`-enabled spec twice. A complete fixed policy must be supplied
before execution; representative invocation:

```bash
pgworkbench benchmark ab-run --runtime native --run-id config-ab \
  --strict \
  --storage-path /path/to/postgres-data --storage-label postgres-data \
  --client-placement same-host \
  --min-memory-available-pct 25 --min-storage-available-pct 30 \
  --max-load-1m-per-cpu 0.5 \
  --required-clocksource tsc --required-governor performance \
  --required-client-placement same-host \
  pgbench/baseline pgbench/candidate

pgworkbench benchmark ab-show --json <ab-run>
pgworkbench benchmark ab-verify --json <ab-run>
pgworkbench benchmark ab-bundle <ab-run> generated/config-ab.tar.gz

# Same-version native subject bounded to executable-byte identity; source/build
# identity, dependency identity, and source-patch causality remain unverified.
pgworkbench benchmark ab-run --runtime native \
  --subject-dimension native_toolchain \
  --baseline-native-bindir /absolute/postgres-a/bin \
  --candidate-native-bindir /absolute/postgres-b/bin \
  [complete qualification options] \
  pgbench/source-patch pgbench/source-patch

# After extraction, require and verify the complete bundle inventory.
pgworkbench benchmark ab-verify --json --bundle \
  <extracted-root>/runs/benchmark-ab/<run-id>
```

The actual clocksource, governor, placement, headroom thresholds, storage path,
and storage label are operator inputs; the values above are illustrative, not
portable defaults. A terminal decision other than `passed` makes `ab-run`
return nonzero after preserving a completed artifact when finalization was
possible. `ab-show` reads the assertion; `ab-verify` independently reopens the
series and bookends, reconstructs blocks, reruns analysis, and derives the
terminal result.

A successful `ab-verify` certifies artifact consistency. Read the
performance decision separately. For example, an unqualified host can
produce `decision=inconclusive` even when the nested statistical analysis
reports `improved`. Neither result guarantees lower tail latency.

The text verifier also shows the median of the per-trial transaction p99
latencies in microseconds when both arms have complete, unsampled logs
for every trial with no failed or skipped transactions. It gives each
trial equal weight. This differs from a p99 calculated by pooling all
transactions. Check the minimum trial size before interpreting a tail
estimate. With few transactions, a single slow request can dominate it.
This descriptive comparison does not change the protocol, JSON, decision
or exit status.

The target live layout keeps the A/B orchestration artifact separate from the
ordinary immutable series that it references:

```text
runs/benchmark-ab/<run-id>/
├── protocol.json
├── result.json                       (authoritative blocks embedded)
├── blocks.tsv
├── summary.md
├── qualification/
│   ├── before.json
│   └── after.json
├── toolchains/                       (native_toolchain only)
│   ├── baseline/{manifest.json,bin/...}
│   └── candidate/{manifest.json,bin/...}
└── blocks/
    ├── 001-ab.json
    ├── 002-ba.json
    └── ...

runs/benchmarks/<run-id>-a/
└── <ordinary baseline benchmark-series tree>

runs/benchmarks/<run-id>-b/
└── <ordinary candidate benchmark-series tree>
```

All references in `result.json` are portable. Protocol and qualification file
references are relative to the A/B run directory; the two series references are
relative to the inferred repository or extracted-bundle artifact root. The A/B
bundle captures the full transitive closure: the A/B directory, both complete
series, and every linked experiment run. Relocated verification checks
containment and never depends on the producer's old absolute path.

For native series the verifier checks the toolchain directory and file
modes, including the copies inside each arm. Extract your own bundle into
a fresh directory with `tar -xpzf` to preserve them under a restrictive umask.
The deterministic archive extracts as:

```text
pgworkbench-benchmark-ab-<run-id>/
├── benchmark-ab-bundle.json
└── runs/
    ├── benchmark-ab/<run-id>/...
    ├── benchmarks/<run-id>-a/...
    ├── benchmarks/<run-id>-b/...
    ├── <baseline-linked-trial-run>/...
    ├── <candidate-linked-trial-run>/...
    └── ...
```

Bundle creation first verifies the live A/B artifact and both series, rejects
symlinks/non-regular sources, copies the complete linked-run closure, sorts the
inventory by portable path, and records every file's size and SHA-256 digest.
The inventory follows
[`benchmark-ab-bundle-inventory.schema.json`](../schemas/benchmark-ab-bundle-inventory.schema.json)
and does not list itself. `ab-verify --bundle` requires it and fails on an
unsafe, missing, changed, duplicate, or extra regular file.

The producer, reader, live/bundle verifier, deterministic complete-closure
bundle, all three A/B JSON contracts, complete tamper matrix, and clean
relocated-bundle release gate are implemented in the candidate. The release
gate is exercised by `internal/benchmarkab/release_gate_test.go` and enters
`make release-check` through the Go test suite. Code in a working tree or one
locally verified run is still not published release or independent
reproduction evidence.
