# Immutable benchmark study design

`benchmark design-create` is an offline planning step between A/A calibration
and fixed-design study execution. It creates two closed versioned artifacts:

- `pgworkbench.benchmark-noise-profile/v1`, derived from one independently
  verified A/A run;
- `pgworkbench.benchmark-design/v2`, a prospective fixed-size study design.

Existing v1 designs remain readable and independently verifiable with their
original bytes and digests. They are reported as `legacy-planning-only` and
cannot pass the current-method eligibility check. The producer creates only
v2; it does not upgrade or reinterpret an existing artifact. The descriptive
noise profile and transport inventory retain v1 because their wire semantics
have not changed.

The command does not start PostgreSQL, run a workload, change an existing A/A
artifact, or alter the A/B v3 protocol. The synthetic local M2.1 evidence is
complete, while M2.1 remains acceptance-pending until native and Docker A/A
bundles pass permission-preserving relocated verification on the exact final
SHA on a qualifying Linux host. The M2.3a [offline study
preflight](benchmark-study.md) verifies v2 artifacts, checks prospective
`pg_config` specifications, and previews the balanced schedule. The separate
M2.3b [study execution protocol](benchmark-study-execution.md) consumes the
verified design and binds fresh outcome evidence; it does not promote local
synthetic checks into Linux or full method acceptance.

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

## Model and analysis (v2)

The user predeclares a positive minimum detectable regression magnitude, a
non-negative practical regression threshold, a confidence level, a power
target, and a randomization seed. The detectable magnitude
must be greater than the practical threshold. The first is positive and the
threshold is non-negative on the direction-normalized effect scale; a
regression outcome itself is on the negative side of that scale.

The operator must explicitly acknowledge independent identically distributed
normal unit centers, with the same positive population variance in calibration
and the future study. This is a model assumption, not something five A/A units,
bookend qualification, or artifact verification can establish. Dependence,
drift, skewness, heavy tails, and variance changes are outside this contract.
There is no general robustness claim.

The estimand is the population **mean of complete AB/BA unit centers**. The
analysis kernel computes the same sample mean used by the planning model:

```text
ci = mean(unit_centers) +/- t_quantile((1+confidence)/2, n-1) * sample_sd / sqrt(n)
regression criterion: ci.upper < -practical_regression_threshold_pct
```

The interval is the finite-sample normal-model interval, not a bootstrap or
normal large-sample approximation. A zero or unrepresentable observed study SD
fails closed. The offline analysis kernel does not execute a study or issue a
runtime decision. See [NIST's mean confidence limits](https://www.itl.nist.gov/div898/handbook/eda/section3/eda352.htm).

## Fixed sample-size planning (v2)

Only the profile's sample SD of unit centers enters the new estimator; the
retained MAD and legacy maximum are descriptive, not substituted into v2.
Calibration uncertainty is recorded using a one-sided 95% upper sigma bound:

```text
sigma_upper = calibration_sample_sd * sqrt((m-1) / chi_square_quantile(.05,m-1))
planning_sigma = max(sigma_upper, declared_minimum_noise_scale)
delta = minimum_detectable_effect_pct - practical_regression_threshold_pct
lambda(n) = sqrt(n) * delta / planning_sigma
power(n) = P(noncentral_t(n-1, lambda(n)) > t_quantile((1+confidence)/2,n-1))
```

The last line counts only the regression-direction tail, although its critical
value comes from a two-sided interval. Null directional rejection is
`(1-confidence)/2`, not `1-confidence`. See the
[R noncentral-t definition](https://www.stat.ethz.ch/R-manual/R-devel/library/stats/html/TDist.html).
The [one-sided sigma bound](https://www.itl.nist.gov/div898/software/dataplot/refman1/auxillar/sdconfli.htm)
has its own model-conditional coverage. Neither that 95% coverage nor the
requested study power is an unconditional guarantee of achieved power.
The power assertion is conditional on the model and the true study sigma
being no larger than planning sigma. A positive declared floor may increase
the scale, but is not a measured property. Zero SD with zero floor is rejected.

`noncentral-t-unit-mean-enumeration/v2` enumerates every integer n from 5 to 50
and selects the first supported candidate meeting the power target. It records
the complete evaluated prefix, df, t critical, noncentrality, sigma inputs,
coverage, quantile, and planning power. Confidence is restricted to [.80,.99]
and power to [.50,.99], inclusive. No unit-count override is accepted.

The distribution formula is exact under the model; its implementation is
numerical. Power integrates the conditional normal tail against the chi
density. Tail truncation is bounded by 1e-14, while adaptive integration uses
an error estimate of 2e-13 and fails on non-convergence. Planning subtracts a
1e-8 numerical margin, then rounds down to ten decimal places before comparison.
This conservative numerical convention is independently checked; it is not
formal interval arithmetic. A value within the margin of the target may need
one extra unit or fail at the cap. The recorded t critical and noncentrality
are diagnostic values, not inputs to a second rounded power calculation.
Artifact sigma bounds use 46 pinned chi-square quantiles rounded down to twelve
decimal places, then round the upper sigma upward on a 40-bit significand grid
with a small guard. Independent quantile and bit-pattern fixtures cover every
calibration size, keeping serialization stable without lowering planning noise.

The supported bound is 5 through 50 complete units. A target above 50 fails;
the producer never clamps it. `fixed_units` is derived and has no CLI override.
The exclusion policy is `exclude-whole-incomplete-unit-no-replacement`, and the
stopping rule is `fixed-planned-units-no-extension`. Missing data cannot be
replaced with additional observed-result-driven runs.
All planned units are required to remain valid; dropping a unit invalidates
the planned study rather than silently recomputing a smaller powered study.

## Legacy mismatch and independent checks

The v1 planner scaled the SD/MAD of unit centers by `sqrt(pi/2)`, but named an
analysis that takes the median of flattened block effects. These are not the
same statistic. For `AB=X+10, BA=X-10`, normal `X`, and separated order groups,
the latter median is `(min(X)+max(X))/2`. At n=50 the independent seeded
counterexample gives roughly 3.46 times the variance implied by the old
planning SE. V2 cancels the opposite offsets within each complete unit and
uses its mean consistently. This does not change existing A/B v3 analyses.

`internal/benchmarkdesign/testdata/student_t_reference.py` is an independent
Python/NumPy reference: Gauss-Legendre quadrature at 128 and 256 nodes, critical
values, sigma bounds, directional powers, and integer selection boundaries.
The Go suite compares its own implementation against those retained values.
Monte Carlo uses fixed seed 20260908, 20,000 replicates, every n=5..50 and
confidence .80/.95/.99, and standardized effects 0/.5/1. Each coverage/power
rate is checked with the predeclared tolerance `6*sqrt(p*(1-p)/R)+2/R`.
There are 552 normal-model interval/power checks and 46 sigma-bound checks,
plus the order-effect counterexample and no-order control. Dependence and
lognormal examples document failures outside the model; they are not evidence
of wider applicability. These synthetic checks are not Linux qualification.

M2.2a binds the randomization algorithm and seed but does not serialize or
execute an order list. M2.3a regenerates that schedule during offline preflight
without modifying the design. M2.3b consumes the same schedule in its separate
versioned execution protocol. A/B v3 keeps its existing fixed schedule and
wire contract.

## CLI

All design inputs are declared before the artifact is written:

```bash
pgworkbench benchmark design-create \
  --design-id read-only-study-v2 \
  --minimum-detectable-effect-pct 8 \
  --practical-regression-threshold-pct 5 \
  --confidence 0.95 --power 0.80 \
  --assume-independent-normal-centers \
  --randomization-seed 29 \
  --minimum-noise-scale-pct 1 \
  read-only-aa

pgworkbench benchmark design-show --json read-only-study-v2
pgworkbench benchmark design-verify --json read-only-study-v2
pgworkbench benchmark design-bundle \
  read-only-study-v2 generated/read-only-study-v2.tar.gz
```

After mode-preserving extraction, require the enclosing inventory:

```bash
mkdir relocated-design
tar -xpzf generated/read-only-study-v2.tar.gz -C relocated-design
pgworkbench benchmark design-verify --json --bundle \
  relocated-design/pgworkbench-benchmark-design-read-only-study-v2/runs/benchmark-design/read-only-study-v2
```

`design-show` verifies before rendering. `design-verify` recomputes the noise
profile from the A/A closure, recomputes every derived sample-size field from
the retained primitive inputs, and regenerates the summary. It rejects unknown,
duplicate, missing, null, non-canonical, or unbounded JSON content.
The old `--bootstrap-resamples` and `--analysis-seed` design-create flags are
rejected, including explicit zero values. They still belong to their unchanged
A/A and A/B commands where applicable. Human and JSON output reports
`design_use`: `legacy-planning-only` for v1, `model-conditional-planning-only`
for v2. Integrity verification alone is not eligibility for study execution;
the consumer also checks prospective applicability and its runtime contract.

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
