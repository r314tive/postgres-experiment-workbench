# Counterbalanced A/A benchmark calibration

A/A runs the same benchmark subject in two separate execution populations. It
measures noise, order sensitivity, drift, and missing observations before an
A/B study is designed. It does not produce performance verdicts or threshold
decisions.

M2.1 defines three versioned contracts:

- [`pgworkbench.benchmark-aa-protocol/v1`](../schemas/benchmark-aa-protocol.schema.json);
- [`pgworkbench.benchmark-aa-run/v1`](../schemas/benchmark-aa-run.schema.json);
- [`pgworkbench.benchmark-aa-bundle/v1`](../schemas/benchmark-aa-bundle-inventory.schema.json).

The run contract includes a
`pgworkbench.benchmark-aa-source-closure/v1` commitment. Before writing its
digest to `result.json`, the producer scans both arm-series trees and every
distinct linked-run tree. A bounded-memory external sort folds each canonical
path, kind, normalized mode, size, and file digest into one tree digest. The
result stores only the version, scope, counts, total bytes, and digest. This
covers files outside the semantic series and run contracts without embedding a
full inventory in `result.json`.

The 100-block limit allows at most 202 semantic roots. Source scanning stops
above 25,000 files, 25,000 directories, 50,000 combined entries, 3 MiB of
canonical path bytes, or 1 TiB of file bytes. The bundle scanner reserves at
least another 1 MiB for A/A files and parent paths. The limits are enforced
during the scan so an untrusted tree cannot consume unbounded memory or
temporary disk space.

The synthetic local M2.1 evidence is complete. M2.1 remains
acceptance-pending until native and Docker bundles pass permission-preserving
relocated verification on the exact final SHA on a qualifying Linux host.

## Schedule and identity

`arm_a` and `arm_b` are replication roles, not treatments. The protocol binds
one benchmark spec, plan and configuration identity, runtime, and shared
subject label. Separate arm labels and series IDs identify the two trial
populations.

One counterbalance unit contains both orders:

```text
before qualification bookend

unit 1:  block 1 AB: arm_a -> arm_b
         block 2 BA: arm_b -> arm_a
unit 2:  block 3 AB: arm_a -> arm_b
         block 4 BA: arm_b -> arm_a
...

after qualification bookend
```

The scheduler writes the fixed `AB,BA,...` sequence before execution. Every
block contains one fresh execution from each role. The benchmark must be
measurement class and declare an even block count from 10 through 100. Complete
diagnostics require at least five AB/BA units. Transactions, individual blocks,
and observations within a block are not additional independent units.

The runner reuses A/B scheduling, qualification, and effective-settings code
but keeps its historical diagnostic-only block estimator. Design v3 derives
new log contrasts directly from retained raw A/A observations. Both A/A roles must retain the
same plan, comparison key, PostgreSQL configuration, runtime fingerprint,
server version, and stable effective `pg_settings` values. Their series and
trial run IDs must be distinct.

Native A/A uses one operator-selected absolute PostgreSQL bindir. Both roles
bind the same seven-file toolchain identity, each linked native series keeps a
canonical snapshot, and the runner revalidates the selected bytes around arm
execution. This identifies executable bytes, not their source, build,
libraries, or dependencies. Docker A/A records the same bounded image-ID
fields as an ordinary Docker benchmark series; image layers and publisher
identity are outside the contract.

## Qualification

`aa-run` requires an explicit strict host policy covering memory and storage
headroom, load per CPU, clocksource, CPU governor, and client placement. The
benchmark's client placement must match the policy. `--storage-path` is
inspected at execution time but not stored; the protocol retains the
non-sensitive `--storage-label` instead.

The before and after records must verify independently, pass the same policy,
retain the same stable host class, bracket every trial phase, and stay within
`max_bookend_gap_seconds`. A passing assessment is
`recorded-policy-passed`. The records protect stored-content integrity but do
not prove physical host identity, exclusive use, collection provenance, or an
interference-free run.

## Diagnostics

For each complete block, the role contrast is normalized in the benchmark's
declared direction:

```text
higher-is-better: 100 * (arm_b / arm_a - 1)
lower-is-better:  100 * (1 - arm_b / arm_a)
```

The sign shows only the direction of the role contrast. The verifier rebuilds
each block from the two series and recomputes:

- the median complete-block contrast and a percentile cluster-bootstrap
  confidence interval, resampling complete AB/BA units as clusters;
- confidence-interval width as `ci_high_pct - ci_low_pct`;
- dispersion as the median absolute deviation of complete-block contrasts;
- order contrast as the median AB-block contrast minus the median BA-block
  contrast;
- time trend as the least-squares slope of each complete block's
  `(arm_a + arm_b) / 2` center against one-based block number, normalized by
  the median center and reported as percent per block; and
- missing counts and rates by role, schedule position, and order, including
  signed role and position asymmetry rates.

Observed zeroes remain in JSON; unavailable estimates are omitted. Diagnostic
status is `complete`, `partial`, or `unavailable`. Run status is derived
separately as `completed`, `incomplete`, or `invalid`, so a valid artifact may
have a non-completed result.

The schemas contain no acceptable-noise or practical-regression thresholds,
hypothesis-test decisions, winners, or `GO`/`NO-GO` fields. `conclusion` is
always `diagnostic-only`. Calibration values may inform a later predeclared
study design, but not serve as an A/B outcome.

## CLI

Run `host-inspect` first to see which strict values the machine reports. The
values below are examples, not portable defaults:

```bash
pgworkbench benchmark aa-run --runtime native --run-id read-only-aa \
  --native-bindir /absolute/postgresql/bin \
  --subject unchanged-read-only \
  --arm-a-label replicate-a --arm-b-label replicate-b \
  --strict \
  --storage-path /path/to/benchmark-storage --storage-label benchmark-storage \
  --client-placement same-host \
  --min-memory-available-pct 25 --min-storage-available-pct 30 \
  --max-load-1m-per-cpu 0.5 \
  --required-clocksource tsc --required-governor performance \
  --required-client-placement same-host \
  pgbench/read-only

pgworkbench benchmark aa-show --json read-only-aa
pgworkbench benchmark aa-verify --json read-only-aa
pgworkbench benchmark aa-bundle \
  read-only-aa generated/read-only-aa.tar.gz

# Preserve normalized modes during extraction, then verify the inventory from
# the new path. The -p flag also covers a restrictive umask.
mkdir relocated-aa
tar -xpzf generated/read-only-aa.tar.gz -C relocated-aa
pgworkbench benchmark aa-verify --json --bundle \
  relocated-aa/pgworkbench-benchmark-aa-read-only-aa/runs/benchmark-aa/read-only-aa
```

For Docker, omit `--native-bindir` and select `--runtime docker`; the spec and
qualification rules are unchanged. Optional analysis options default to
`--bootstrap-resamples 10000`, `--confidence 0.95`, and `--seed 0`. The default
arm labels are `replicate-a` and `replicate-b`. A change to any label, analysis
option, policy, order, plan, or subject identity produces a new protocol digest
and requires a new run.

The Make wrappers use the same CLI:

```bash
make benchmark-aa-run PGWORKBENCH_RUNTIME=native \
  BENCHMARK_AA_SPEC=pgbench/read-only \
  BENCHMARK_AA_RUN_ID=read-only-aa \
  BENCHMARK_AA_OPTIONS='--native-bindir /absolute/postgresql/bin ...'
make benchmark-aa-show BENCHMARK_AA_RUN=read-only-aa
make benchmark-aa-verify BENCHMARK_AA_RUN=read-only-aa
make benchmark-aa-bundle BENCHMARK_AA_RUN=read-only-aa \
  BENCHMARK_AA_BUNDLE_OUT=generated/read-only-aa.tar.gz
```

`aa-run` returns nonzero if execution cannot be finalized or the preserved
result is not `completed`. `aa-show` verifies the run before displaying it.
`aa-verify` strictly reopens the protocol, qualification records, both series,
every linked trial, raw effective-settings evidence, block files, TSV, and
summary, then recomputes diagnostics and terminal status. It also discovers
the transitive source roots from the verified arm series and compares a fresh
bounded scan with the closure in the result. Adding, removing, or changing a
source entry breaks both live verification and bundle creation.

## Artifact and bundle layout

The live A/A directory references two ordinary series and their linked runs:

```text
runs/benchmark-aa/<run-id>/
├── protocol.json
├── result.json
├── blocks.tsv
├── summary.md
├── qualification/{before.json,after.json}
├── toolchain/{manifest.json,bin/...}    (native only)
└── blocks/{001-ab.json,002-ba.json,...}

runs/benchmarks/<run-id>-a/...
runs/benchmarks/<run-id>-b/...
runs/<linked-trial-run-id>/...
```

Bundle creation verifies the live closure, then copies the A/A run, both
series, and every distinct linked experiment run. Regular files are normalized
to mode `0644` and directories to `0755`; symlinks, hard links, special mode
bits, and non-regular files are rejected. The sorted inventory records file
paths, sizes, digests, and modes, plus directory paths, modes, and both counts.
It excludes itself and binds the run and both series' result digests, plus a
canonical tree digest that includes empty directories.

The source closure accepts readable regular files and traversable directories,
including `0600` files and `0700` directories. It rejects special mode bits,
symlinks, hard links, and non-regular entries. Tree-digest records use the
bundle modes `0644` and `0755`, so the same bytes and paths verify after mode
normalization and relocation. The unsigned binding verifies local integrity,
not authorship of the source trees.

`benchmark-aa-bundle.json` contains the per-entry list. The compact result
commitment detects source additions, removals, or byte changes before bundling;
the inventory checks the exact normalized tree after extraction.

```text
pgworkbench-benchmark-aa-<run-id>/
├── benchmark-aa-bundle.json
└── runs/
    ├── benchmark-aa/<run-id>/...
    ├── benchmarks/<run-id>-a/...
    ├── benchmarks/<run-id>-b/...
    └── <all distinct linked experiment runs>/...
```

The archive uses deterministic ordering and normalized metadata. After
relocation, verification infers the new artifact root, checks the exact file
and directory closure, and reruns semantic verification without the original
absolute path. This verifies internal consistency; publisher authenticity
still requires a trusted external digest, signature, or release provenance.

## Linux VM repeatability profile (diagnostic only)

Use this when Linux in a guest reports a paravirtual clock and has no
CPUFreq policy. Keep the strict command above, including `tsc` and
`performance`, and choose a measurement spec with **at least 12 trials per
arm**. Predeclare two separate run IDs. Run both schedules in full with
the same spec, environment and policy. Expect a nonzero exit from each
`aa-run` because strict qualification failed. Inspect the error and keep
both sets of evidence, including failed attempts. For each run use

```bash
pgworkbench benchmark aa-verify read-only-aa
pgworkbench benchmark aa-vm-profile read-only-aa
```

The second command independently verifies the full source closure and
emits a JSON report linked to the A/A digest. Invalid evidence returns an
error without a report. A valid but rejected window emits `repeatable: false`
and exits nonzero. A zero exit describes only this historical window.

The opt-in `linux-vm-aa/v1` profile requires all of the following.

* Both strict observations must fail **only** the reference clock and
  governor checks. The recorded Linux clock must stay the same and be
  `hyperv_clocksource_tsc_page`, `hyperv_clocksource_msr` or `kvm-clock`.
  CPUFreq must be unavailable. An observed governor mismatch is rejected.
* Require same-host placement, at least 25% available memory, at least 30%
  free storage and load per logical CPU at most 0.5. Stricter configured
  gates still apply. Reject any other strict failure, including changed
  host class, late bookends, incomplete trials and unequal settings.
* Require positive primary measurements, complete diagnostics and sample
  CV at most 10% in each arm. For every consecutive AB/BA unit the
  geometric mean of the two B/A ratios must lie in [0.97, 1.03].
  Check the median B/A ratio separately for each order and the ratio of
  late-half to early-half medians separately for each arm against the
  same bounds. These ratios always use raw values, regardless of direction.
  The CV and ratio bounds are inclusive. Compare the recorded values
  before rounding for display; a printed 1.03 can be just outside the band.

Keep every predeclared window. If either fails, repeatability across the
two windows is unestablished. Compare absolute levels between windows too.
The command evaluates one window at a time and cannot enforce independence
or detect selective reporting. The fixed 3% band is an engineering screen,
not a confidence guarantee. More units give more opportunities to fail it.
Common-mode bias, scheduling pauses, changing Windows activity and tail
regressions can escape these checks. Guest observations do not attest host
frequency, steal time or scheduling isolation. Validate sensitivity separately
with a known change. No VM report is consumed by A/B, design or study
commands. Strict A/A remains incomplete even when this screen passes.

Inspect `warnings` even on success. A verified A/A bootstrap interval
excluding zero flags a directional contrast between identical treatments.
The historical block-median diagnostic and the unit-ratio screen use
different estimators. A small directional contrast can fit inside the
3% budget. Neither interval coverage nor independence is guaranteed with
few units. A missing interval rejects the window.
