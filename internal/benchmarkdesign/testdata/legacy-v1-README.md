# Legacy benchmark-design v1 fixtures

These immutable fixtures were captured from commit
`35638ec1ad17da322afc04868b0e34ecafc5a7b6` with Go 1.26.0 on darwin/arm64,
before the statistical contract was changed to v2. They are synthetic offline
evidence and do not qualify a Linux host or demonstrate achieved power.

`legacy-v1-bundle.tar.gz.b64` contains the exact deterministic output of the v1
`Create` and `CreateBundle` producers, including the noise profile, design,
summary, closed inventory, A/A calibration, both benchmark series and all 20
linked runs. Base64 preserves the archive bytes in a text fixture. The archive
has 316 files and is 70,183 bytes; SHA-256 is
`2760673dbd3bcfad32fee1495a64b0f61a0195a51e1a2843014aeed38e2de3a3`.
Its fixed archive epoch is Unix 1700000000.

The source A/A was produced with `writeDesignAACatalog`,
`syntheticDesignAAOptions`, run ID `legacy-v1-aa`, and an explicit synthetic
engine file containing `#!/bin/sh\nexit 0\n`. This keeps the complete evidence
closure compact without bundling the test executable. Design ID was
`legacy-v1-study`, with `testDesignOptions` as defined at the capture commit.
The A/A measurements have zero effect; the v1 sample-size calculation uses the
declared 0.5 percent floor and its historical median-efficiency factor.

`legacy-v1-nonzero-noise-profile.json` and `legacy-v1-nonzero-design.json` were
captured from `testNoiseProfile(-4, -2, 0, 2, 4)` and the v1 `deriveDesign`, with
design ID `legacy-v1-nonzero-study`. This separate numerical fixture covers
nonzero calibration noise, 14 planned units, and the exact historical formula.
Its source references are synthetic digest placeholders; full source-closure
verification is covered by the archive fixture.

Compatibility tests load and independently rederive the captured v1 artifacts
without invoking the current design producer. Do not regenerate these fixtures
with a new implementation or update them to satisfy a failing compatibility
test. A changed contract requires a new version and separate fixtures.
