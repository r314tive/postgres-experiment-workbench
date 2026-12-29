# Offline benchmark study preflight

`benchmark study-preflight` checks whether two prospective `pg_config` study
specifications can consume a verified `pgworkbench.benchmark-design/v3` and
previews its deterministic balanced schedule. It is the offline M2.3a consumer,
not a study runner.

A successful result means only `offline-plan-compatible`. It does not start
PostgreSQL, invoke a benchmark driver, inspect the current host, reserve a run,
or rewrite input files. It cannot establish effective PostgreSQL settings,
runtime readiness, a performance result, achieved power, or the model's
applicability to a later execution. A calibration's recorded host policy is
retained evidence, not qualification of the machine printing this preview.

The [study execution protocol](benchmark-study-execution.md) uses the mean
of directed log ratios and a Student-t interval. [A/B v4](benchmark-ab.md)
uses the median of the same paired contrasts and a percentile bootstrap.
It does not consume study designs.

## CLI

```text
pgworkbench benchmark study-preflight [--json] \
  --design <design-id-or-directory> \
  --baseline <benchmark-spec> --candidate <benchmark-spec>
```

Prepare separate prospective benchmark specs after examining the verified
design. For example, if the design has `N=7` complete units and practical
regression threshold `5`, both validated study plans must have these values.
They can be declared explicitly in each study spec:

```dotenv
BENCHMARK_TRIALS=14
BENCHMARK_MIN_VALID_TRIALS=14
BENCHMARK_REGRESSION_THRESHOLD_PCT=5
```

Keep the other protocol dimensions from calibration. The baseline configuration
must match calibration; select the candidate configuration as the declared
`pg_config` subject difference. A new count or threshold requires a new spec
file, not an in-memory override of the calibration plan. After creating those
specs, preview them, for example:

```bash
pgworkbench benchmark study-preflight \
  --design read-only-study-v3 \
  --baseline pgbench/study-baseline --candidate pgbench/study-candidate

pgworkbench benchmark study-preflight --json \
  --design read-only-study-v3 \
  --baseline pgbench/study-baseline --candidate pgbench/study-candidate
```

The example study-spec names are operator-created inputs, not shipped presets.
There is no flag to override the design's seed, fixed count, practical
threshold, analysis, or stopping rule during preflight. Invalid input or a
conflict fails instead of producing a compatible preview.

## Verified inputs

Preflight requires the full independent design verification, not just loading
`design.json` or checking its self-digest. It reopens the noise profile and
retained A/A protocol, results, arm series, linked trial runs, raw sources,
effective-settings records, qualification bookends, and source closure, then
re-derives the profile and the design's fixed-size plan. Missing or tampered
transitive evidence fails before compatibility or schedule output.

The entire retained source closure must still be available. An extracted design
bundle can supply it after permission-preserving relocation; pointing at a
standalone copied `design.json` cannot. Design v1 is planning-only. Design v2 can be verified and replayed
inside an existing study v1, but cannot start a new study. Run `design-create`
under a new ID with the retained A/A evidence, then use the v3 design's
count and threshold; the required count can change.

Both prospective specs are loaded and validated against their own source
bytes and declared protocol. Their original identities remain visible; no
spec, trial count, threshold, or digest is silently changed to obtain a match.
The first consumer requires measurement-class `pgbench` plans whose allowed
subject differences are exactly `[pg_config]`.
The calibration population remains `design-only-not-outcome`, never a source
of prospective study observations.

Each prospective spec, workload, experiment, topology, optional workload script,
and PostgreSQL config is reread as a bounded regular non-symlink file of at most
1 MiB and must match its plan digest. Specs are reparsed and checked against
the normalized declarations; configuration setting names come from those same
digest-matched bytes. PostgreSQL configs must be non-empty. A changing input
fails instead of mixing new file bytes with old planning fields. The design
file must still match its verified canonical JSON bytes.

## Versioned applicability

`pgworkbench.benchmark-study-applicability/v1` is a separate compatibility
projection, not a new interpretation of the old comparison key. Starting from
the benchmark protocol identity, its canonical, version-wrapped digest
normalizes only these fields:

| Identity field | Projection value | Why it differs from the old comparison key |
| --- | --- | --- |
| `pg_config`, `pg_config_digest` | Empty strings | The explicitly supported study subject dimension |
| `trials`, `min_valid_trials` | Zero | Calibration count and prospective fixed study count may differ |
| `regression_threshold_pct` | Unset | Calibration is diagnostic; the prospective threshold comes from the design |

These values exist only in the projection. Zero trials or an unset threshold
never becomes an executable study plan. All other protocol dimensions remain
bound, including experiment/workload/config-independent source digests,
topology, reset and cache policies, collectors, resource and client placement,
metric direction, and workload randomization. The schedule seed is a separate
design input, not a replacement for the workload's own random seed.

The calibration, baseline, and candidate must have the same applicability
digest. In addition:

- the baseline configuration name and exact byte digest must match the
  calibrated configuration;
- the candidate configuration must have a different name and different exact
  bytes from baseline; no-op candidates and other subject dimensions are
  rejected;
- both validated study plans must have the design's fixed block count `2N` as
  `trials` and `min_valid_trials`, and the exact practical regression threshold;
- the baseline and candidate must retain equal existing comparison-key digests.

The prospective spec identifiers and source-file digests need not equal the
calibration spec's: explicitly declaring the later count and threshold changes
those input files. That allowance does not exclude any additional protocol
dimension or permit editing the retained calibration. Configuration byte
differences also do not prove an effective GUC difference: only runtime
evidence can observe that. Model assumptions such as common
calibration/study variance remain assumptions even when the applicability
digest matches.

## Balanced schedule contract

The design fixes
`balanced-unit-orientation-splitmix64-fisher-yates/v1` and an integer seed from
`0` through `9007199254740991` (`2^53-1`). Supported designs contain `N=5..50`
complete counterbalance units.

Each unit contains two blocks, one `AB` and one `BA`, where `A` is baseline and
`B` is candidate. The unit's orientation is either `[AB, BA]` or `[BA, AB]`.
Each block contains one fresh execution from each arm. Therefore:

```text
N units = 2N blocks = 2N trials per arm = 4N individual arm executions
```

The independently reproducible algorithm is:

1. Initialize a 64-bit unsigned SplitMix64 state directly with the seed.
2. Build the initial list with `floor(N/2)` units oriented `[AB, BA]`, followed
   by `floor(N/2)` units oriented `[BA, AB]`.
3. For odd `N`, draw `bounded(2)` first and append one extra unit: `0` selects
   `[AB, BA]`, `1` selects `[BA, AB]`. Even `N` consumes no draw here.
4. Shuffle by descending Fisher-Yates: for `i=N-1` down through `1`, draw
   `j=bounded(i+1)` and exchange list elements `i` and `j`.
5. Number the resulting units from one in execution order. Every unit keeps
   both blocks in its selected orientation.

Each SplitMix64 output adds `0x9e3779b97f4a7c15` to the state, then applies:

```text
z = state
z = (z xor (z >> 30)) * 0xbf58476d1ce4e5b9
z = (z xor (z >> 27)) * 0x94d049bb133111eb
output = z xor (z >> 31)
```

Addition and multiplication wrap modulo `2^64`; shifts are logical unsigned
shifts. For a positive bound `b`, `bounded(b)` repeatedly draws an output `x`
until `x >= (2^64 mod b)`, then returns `x mod b`. Rejection removes the lower
prefix, not the upper suffix, and every rejected draw advances state. These
details, including the odd-unit draw before shuffling, are part of the
versioned algorithm. A language's standard shuffle or PRNG is not a substitute.

Even schedules have equal orientation counts; odd schedules differ by exactly
one, with the extra orientation selected from the seed. Every unit still has
both orders. A unit in JSON is represented as, for example,
`{"index":1,"orders":["BA","AB"]}`; the index is its post-shuffle position,
not its position in the initial population.

## Evidence and limits

The preview exposes the design's semantic and file digests, calibration
identity and source closure, applicability schema and digest, population,
prospective spec/protocol/comparison/configuration identities, declared
effective-settings names, counts, practical threshold, and regenerated
schedule. Its own digest is SHA-256 of the compact Go JSON representation with
the `digest` field set to the empty string. Text and JSON describe
the same offline plan. This is not an immutable execution artifact or evidence
that its orders have been run. There is no preview-import or preview-verify
command: recompute preflight against the source inputs. Changing any input
requires another preflight; retaining a prior successful preview cannot
authorize changed bytes.

The local gate covers independent schedule vectors, all supported unit counts
and seed boundaries, compatibility conflicts, legacy/unknown inputs, and
transitive evidence tampering. It does not replace the separate study runner's
failure journal, effective-settings observations, or missingness analysis;
neither local contract replaces real-host A/A acceptance.

M2.1 remains pending until native and Docker A/A artifacts and bundles both
verify after permission-preserving relocation on a qualifying Linux host at
the same exact final full commit SHA. Offline development can continue while
that host is unavailable. See the separate [development and acceptance
queues](post-v0.2-roadmap.md#development-queue).
