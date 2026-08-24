# Counterbalanced A/A benchmark calibration

The A/A path runs one unchanged benchmark subject through two fresh execution
populations. Its purpose is to expose noise, order sensitivity, drift, and
missing observations before an A/B study is designed. It never decides that a
change improved, regressed, or passed a threshold.

M2.1 defines three versioned contracts:

- [`pgworkbench.benchmark-aa-protocol/v1`](../schemas/benchmark-aa-protocol.schema.json);
- [`pgworkbench.benchmark-aa-run/v1`](../schemas/benchmark-aa-run.schema.json);
- [`pgworkbench.benchmark-aa-bundle/v1`](../schemas/benchmark-aa-bundle-inventory.schema.json).

The run contract also embeds the versioned
`pgworkbench.benchmark-aa-source-closure/v1` commitment. Before `result.json`
receives its digest, the producer scans both complete arm-series trees and
every distinct linked-run tree. A bounded-memory external sort streams every
canonical path, kind, normalized mode, size, and file digest into one tree
digest; the result retains only the version, scope, root/file/directory counts,
total bytes, and digest. This closes source entries that the ordinary semantic
series and run verifiers do not interpret without making `result.json` grow by
one inventory row per source entry.

The fixed 100-block ceiling implies at most 202 semantic roots. Source scanning
also fails closed above 25,000 files, 25,000 directories, 50,000 combined
entries, 3 MiB of canonical path bytes, or 1 TiB of file bytes. The bundle
scanner reserves at least another 1 MiB for the A/A files and parent paths. These bounds
apply while scanning, before an untrusted live tree can consume unbounded
memory, temporary-disk space, or result JSON.

M2.1 acceptance remains pending until the synthetic, native, and Docker gates
all pass, including relocated bundle verification, on one unchanged commit.

## Schedule and identity

`arm_a` and `arm_b` are replication roles, not treatments. The protocol binds
one benchmark spec, one plan and configuration identity, one runtime, and one
shared subject label. Distinct arm labels and series IDs keep the two trial
populations separate.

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

The scheduler writes the complete fixed `AB,BA,...` sequence before execution.
Every block contains one fresh execution from each role. A benchmark must be
measurement class, declare an even number of 10 to 100 trials, and provide at
least five complete AB/BA units for complete diagnostics. Transactions,
individual blocks, and the two observations inside a block do not become extra
independent units.

The runner reuses the paired scheduling, qualification, and effective-settings
mechanics used by A/B without changing the A/B v3 artifact contract. A/A adds
no subject-difference mode: both roles must retain the same plan, comparison
key, PostgreSQL configuration, runtime fingerprint, server version, and stable
effective `pg_settings` values. The linked series and trial run IDs must remain
distinct.

Native A/A uses one operator-selected absolute PostgreSQL bindir. The protocol
binds and snapshots the same seven-file toolchain identity for both roles, every
linked native series keeps its own canonical snapshot, and the selected bytes
are revalidated around arm execution. This is executable-byte identity, not
source, build, library, or dependency provenance. Docker A/A records the same
bounded image-ID population fields as ordinary Docker benchmark series; it
does not capture image layers or establish publisher identity.

## Qualification

`aa-run` requires an explicit strict host policy. At minimum it fixes memory
and storage headroom, load per CPU, clocksource, CPU governor, and client
placement. The declared benchmark client placement must match the policy.
`--storage-path` is inspected at execution time but is not serialized;
`--storage-label` is the non-sensitive identity retained in the protocol.

The before and after records must verify independently, pass the exact same
policy, retain the same stable recorded host class, bracket every trial phase,
and stay within `max_bookend_gap_seconds`. A successful assessment is
`recorded-policy-passed`. These unsigned observations protect recorded-content
integrity; they do not prove physical host identity, exclusive use, collection
provenance, or the absence of interference between the two bookends.

## Diagnostics

For each complete block, the role contrast is normalized in the benchmark's
declared direction:

```text
higher-is-better: 100 * (arm_b / arm_a - 1)
lower-is-better:  100 * (1 - arm_b / arm_a)
```

Positive and negative values are signed contrasts only. The verifier
reconstructs every block from the two series and recomputes:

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

Exact observed zeroes remain present in JSON. Unavailable estimates are
omitted. Diagnostic status is `complete`, `partial`, or `unavailable`; the run
status is independently derived as `completed`, `incomplete`, or `invalid`.
A structurally valid artifact can honestly report a non-completed status.

There are deliberately no acceptable-noise thresholds, practical-regression
thresholds, hypothesis-test decisions, winners, or `GO`/`NO-GO` fields in
these schemas. `conclusion` is always `diagnostic-only`. Calibration values may
inform a later predeclared study design, but they cannot be reused as an A/B
outcome.

## CLI

Use `host-inspect` first to learn which strict values the selected machine can
actually report. The values below are illustrative, not portable defaults:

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

# Preserve normalized modes when extracting, including under a restrictive
# umask, then require the inventory and verify from the new path.
mkdir relocated-aa
tar -xpzf generated/read-only-aa.tar.gz -C relocated-aa
pgworkbench benchmark aa-verify --json --bundle \
  relocated-aa/pgworkbench-benchmark-aa-read-only-aa/runs/benchmark-aa/read-only-aa
```

Docker uses the same single-spec and qualification contract; omit
`--native-bindir` and select `--runtime docker`. Analysis controls are optional:
`--bootstrap-resamples` defaults to `10000`, `--confidence` to `0.95`, and
`--seed` to `0`. The default arm labels are `replicate-a` and `replicate-b`.
Changing a label, seed, confidence level, policy, order, plan, or subject
identity changes the protocol digest and requires a new run.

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

`aa-run` returns nonzero when the preserved result is not `completed` or when
execution cannot be finalized. `aa-show` verifies and then displays the stored
result. `aa-verify` strictly reopens the protocol, qualification
records, both series, every linked trial, effective-settings raw evidence,
block files, TSV, and summary, then re-derives diagnostics and terminal status.
It independently discovers the transitive source roots from the verified arm
series and compares a fresh bounded scan with the closure already bound into
the result; an added, removed, or changed source entry makes both live
verification and bundle creation fail.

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

Bundle creation first verifies the live closure, then copies the A/A run, both
series, and every distinct linked experiment run. It normalizes regular files
to mode `0644` and directories to `0755`, rejects symlinks, hard links, special
mode bits, and non-regular files, and inventories sorted file
path/size/digest/mode records plus sorted directory path/mode records and both
counts. The inventory excludes itself and binds the run and both series result
digests plus a canonical tree digest over both entry sets, including empty
directories.

The embedded source closure accepts readable real regular files and traversable
real directories, including private `0600` files and `0700` directories. It
rejects special mode bits, symlinks, hard links, and non-regular entries. Its
tree-digest records use the canonical bundle modes `0644`/`0755`, so the same
source bytes and paths verify after safe mode normalization and relocation.
The binding is unsigned local integrity evidence, not proof of who produced
the source trees.

The detailed per-entry list belongs to `benchmark-aa-bundle.json`. The compact
result commitment and the bundle inventory therefore serve different checks:
the former detects any post-result source addition, removal, or byte drift
before bundling, while the latter proves the exact normalized extracted tree.

```text
pgworkbench-benchmark-aa-<run-id>/
├── benchmark-aa-bundle.json
└── runs/
    ├── benchmark-aa/<run-id>/...
    ├── benchmarks/<run-id>-a/...
    ├── benchmarks/<run-id>-b/...
    └── <all distinct linked experiment runs>/...
```

The archive uses deterministic ordering and normalized metadata. Relocated
verification infers the new artifact root, checks the exact file and directory
closure, and reruns semantic verification without consulting the producer's
old absolute path. This establishes internal consistency of unsigned evidence;
publisher authenticity still requires an external trusted digest, signature,
or release provenance.
