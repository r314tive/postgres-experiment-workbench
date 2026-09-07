# Immutable benchmark study design

`benchmark design-create` is an offline planning step between A/A calibration
and a future A/B execution protocol. It creates two closed versioned artifacts:

- `pgworkbench.benchmark-noise-profile/v1`, derived from one independently
  verified A/A run;
- `pgworkbench.benchmark-design/v1`, a prospective fixed-size study design.

The command does not start PostgreSQL, run a workload, change an existing A/A
artifact, or alter the A/B v3 protocol. The synthetic local M2.1 evidence is
complete, while M2.1 remains acceptance-pending until native and Docker A/A
bundles pass permission-preserving relocated verification on the exact final
SHA on a qualifying Linux host. The M2.2a artifacts are not consumed by
benchmark execution yet; that integration and the balanced schedule belong to
later versioned work.

## Input gate

The producer calls the independent A/A verifier and accepts only a run with:

- terminal `status=completed` and `conclusion=diagnostic-only`;
- complete diagnostics over at least five complete AB/BA units;
- `recorded-policy-passed` qualification bookends;
- stable, equal effective settings across the two replication roles;
- no missing block observations or unresolved reasons; and
- the complete series, linked-run, raw-source, and source-closure evidence still
  available below the same artifact root.

Loading a plausible `result.json` is insufficient. The verifier reopens the
A/A protocol, both series, all linked trials, qualification records, effective
settings sources, block files, summaries, and source closure before a profile
is derived.

The calibration reference binds the exact result and protocol file bytes, both
semantic self-digests, and the A/A source-closure tree digest. It is always
`design-only-not-outcome`: the calibration population cannot also be an A/B
outcome.

## Noise estimate

One independent observation is a complete counterbalance unit, not an
individual transaction, trial, or block. For each unit the profile retains the
AB and BA block effects and computes its center:

```text
unit_center = (AB_effect_pct + BA_effect_pct) / 2
```

The `counterbalanced-unit-noise/v1` estimator records the sample standard
deviation of unit centers and a normal-consistent MAD estimate:

```text
robust_sigma = 1.482602218505602 * median(abs(center - median(center)))
calibration_scale = max(sample_stddev, robust_sigma)
```

The profile also retains the A/A interval, block-level MAD, order contrast,
time trend, and complete missingness diagnostics. These values remain
`calibration-only`; they do not define an acceptable-noise threshold, prove
equivalence, or issue a performance decision.

## Fixed sample-size estimate

The user predeclares a positive minimum detectable regression magnitude, a
non-negative practical regression threshold, a confidence level, a power
target, two seeds, and the analysis resample count. The detectable magnitude
must be greater than the practical threshold. The first is positive and the
threshold is non-negative on the direction-normalized effect scale; a
regression outcome itself is on the negative side of that scale.

An optional `minimum_noise_scale_pct` is an explicit conservative planning
assumption. It may raise, but never lower, the scale observed in A/A. Exact-zero
calibration with no positive floor is rejected rather than treated as proof of
a noiseless system.

`normal-approximation-counterbalanced-cluster-median/v1` computes:

```text
base = max(calibration_scale, minimum_noise_scale_pct)
sigma = sqrt(pi / 2) * base
delta = minimum_detectable_effect_pct - practical_regression_threshold_pct
raw_units = ((z((1 + confidence) / 2) + z(power_target)) * sigma / delta)^2
fixed_units = max(5, ceil(raw_units))
fixed_blocks = 2 * fixed_units
required_valid_units = fixed_units
```

The v1 method rounds both z-quantiles and `raw_units` upward to 12 decimal
places before serialization and applies the integer `ceil` to that canonical
`raw_units`. The directed rounding cannot reduce the planned unit count or turn
a value just above the 50-unit bound into an accepted design. It also keeps the
versioned artifact and integer boundary stable across supported Go toolchains
instead of binding validity to last-bit changes in a standard-library
inverse-normal approximation.

The planning assumption is
`independent-symmetric-unit-centers-normal-approximation`. The median-efficiency
factor aligns the approximation with the future cluster-median analysis, but
the calculation remains a planning estimate. `power_target` is not a measured
or guaranteed achieved power.

The supported bound is 5 through 50 complete units. A target above 50 fails;
the producer never clamps it. `fixed_units` is derived and has no CLI override.
The exclusion policy is `exclude-whole-incomplete-unit-no-replacement`, and the
stopping rule is `fixed-planned-units-no-extension`. Missing data cannot be
replaced with additional observed-result-driven runs.

M2.2a binds the future randomization algorithm and seed but does not serialize
or execute an order list. Regenerating the balanced schedule and introducing a
new execution protocol are M2.3 work. A/B v3 keeps its existing fixed schedule
and wire contract.

## CLI

All design inputs are declared before the artifact is written:

```bash
pgworkbench benchmark design-create \
  --design-id read-only-study-v1 \
  --minimum-detectable-effect-pct 8 \
  --practical-regression-threshold-pct 5 \
  --confidence 0.95 --power 0.80 \
  --bootstrap-resamples 10000 \
  --analysis-seed 17 --randomization-seed 29 \
  --minimum-noise-scale-pct 1 \
  read-only-aa

pgworkbench benchmark design-show --json read-only-study-v1
pgworkbench benchmark design-verify --json read-only-study-v1
pgworkbench benchmark design-bundle \
  read-only-study-v1 generated/read-only-study-v1.tar.gz
```

After mode-preserving extraction, require the enclosing inventory:

```bash
mkdir relocated-design
tar -xpzf generated/read-only-study-v1.tar.gz -C relocated-design
pgworkbench benchmark design-verify --json --bundle \
  relocated-design/pgworkbench-benchmark-design-read-only-study-v1/runs/benchmark-design/read-only-study-v1
```

`design-show` verifies before rendering. `design-verify` recomputes the noise
profile from the A/A closure, recomputes every derived sample-size field from
the retained primitive inputs, and regenerates the summary. It rejects unknown,
duplicate, missing, null, non-canonical, or unbounded JSON content.

## Artifact and bundle layout

The live artifact is immutable and contains no copied runtime evidence:

```text
runs/benchmark-design/<design-id>/
├── noise-profile.json
├── design.json
└── summary.md
```

Its deterministic bundle adds the complete transitive A/A closure:

```text
pgworkbench-benchmark-design-<design-id>/
├── benchmark-design-bundle.json
└── runs/
    ├── benchmark-design/<design-id>/...
    ├── benchmark-aa/<aa-run-id>/...
    ├── benchmarks/<arm-a-series-id>/...
    ├── benchmarks/<arm-b-series-id>/...
    └── <all distinct linked A/A trial runs>/...
```

Files are normalized to `0644` and directories to `0755`. The inventory binds
the design, profile, A/A, and series identities plus the sorted closed file and
directory sets, byte total, normalized modes, and tree digest. Verification
rejects additions, removals, content or mode changes, path traversal, symlinks,
hard links, and non-regular entries. The archive uses deterministic ordering
and timestamps and is verified again against a fixed source inventory before
publication.

Self-digests provide integrity, not authorship. Someone who deliberately
changes an operator-declared design input and recomputes all unsigned artifacts
has created a different internally valid design, not an undetectable mutation
of a trusted identity. A trusted external digest, signature, or release
provenance is required when authorship matters.
