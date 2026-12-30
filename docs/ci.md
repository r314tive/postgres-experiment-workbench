# CI

The default GitHub Actions workflow runs:

```bash
make check
make test
make scan-artifacts
```

The native PostgreSQL 16 job runs `make native-test` and [`make try`](try-workbench.md).
New commits to a PR cancel its superseded `check` runs. Native check artifacts
are kept for three days on PRs and seven days on main. The starter's private
cluster is not uploaded.

Before Docker-backed runtime tests, CI assigns dynamic localhost ports for the
PostgreSQL, replica, logical subscriber, PgBouncer, and upgrade containers. This
keeps the workflow independent from whatever fixed ports are already occupied on
the runner.

`make check` is the no-Docker static and synthetic gate. It covers:

- offline [review-bench](../research/review-bench/README.md#local-replay) and
  [wait-sampling](../research/wait-sampling/README.md#check-the-observations-without-a-server)
  tests using the Python 3.9+ standard library;
- Go unit tests plus profile, environment-spec, patchset, workload, and dataset
  validation;
- run-artifact verification and environment-spec reference/schema rendering;
- experiment source/expanded/JSON plans, matrix JSON plans, profile SQL plans,
  topology inspection, workload/dataset Markdown and JSON plans, and source-check
  plans;
- source-check artifact classification, topology parser tests, and failure
  scanning.

It also runs `make schema-check`, a network-independent Go gate. This validates
and compiles every repository schema as Draft 2020-12, resolves local `$ref`
values, checks JSON formats with an ECMA-compatible pattern engine, and tests
tracked plus representative positive/negative artifacts. Runtime verifiers
retain responsibility for cross-file and byte-integrity rules outside JSON
Schema.

`make test` is the full local runtime verification and uses Docker Compose.
`make release-check` is the local pre-release gate: it runs doctor checks,
static checks, quickstart, full runtime tests, artifact scans, privacy scan, and
the local `pgworkbench` build.

The native job is pinned to Ubuntu 24.04 and PostgreSQL 16. It uploads the
versioned native run artifacts even when the job fails. This is useful failure
evidence, but the candidate support ledger is qualified by the separate
`compatibility` workflow described below.

## Compatibility qualification

`.github/workflows/compatibility.yml` maps one CI job to every candidate cell in
`compatibility/matrix.json`:

- Docker on Linux/amd64 with PostgreSQL 16 for `single`, `primary-replica`,
  `logical-replication`, and `pgbouncer`;
- Docker on Linux/amd64 with an observed PostgreSQL 15 source and PostgreSQL 16
  target for `multi-version-upgrade`;
- native PostgreSQL 16 `single` on Linux/amd64 and Darwin/arm64.

The Docker jobs assert the runner and daemon architecture, the configured image
references, the container image IDs and registry digests, and the live
`server_version_num` of every PostgreSQL node. The native jobs install a
major-pinned PostgreSQL 16 package and assert both host architecture and the
observed run-manifest fingerprint. Every job uploads its identity, pack,
image/version, diagnostics, manifest, and verdict evidence.

On macOS, source, draft and published builds exercise [SQL handoff](sql-review.md).
Only the portable JSON is transferred. A second workspace compares its own
SQL, exports the input and repeats both a correct cleanup and a delete that
loses the cutoff row. The test also rejects a redundant backfill. Trial
workspaces stay on the runner, outside the uploaded evidence.

From a checkout, build `generated/bin/pgworkbench` as in the
[quick start](../README.md#quick-start) and run `bash tests/handoff_live.sh`.
This also tests tampered archives with Go. From the root of an unpacked
macOS build, run `bash tests/handoff_live.sh --archive`. This uses the
packaged binary with Go and Git absent from PATH. Both modes run fifteen
disposable clusters sequentially and retain their work under `generated/`.
Published archives through 0.2.6 predate SQL handoff. Rechecking them
runs only the earlier runtime checks.

PR compatibility artifacts expire after three days. Main, manual and release
compatibility runs and release aggregate evidence retain the 90-day window.
Before a v1 decision, copy the green candidate run's artifacts into the
release-specific durable evidence location required by the completion contract;
workflow retention is not permanent publication. For tag releases, post-draft
read-only sealing binds artifacts by API ID, name, and digest to the full
candidate and fixed seven-cell set. The local evidence adapter consumes these
records, but durable storage and authorization remain separate requirements.
The draft external-driver gate uses the same 90-day retention, but its artifact
is metadata-only. Any durable copy must preserve the metadata archive and
checksum byte-for-byte. Third-party drivers, build outputs, generated scripts,
databases, logs, and full execution directories are never copied into Actions
or release evidence. This is a
technical compliance boundary, not legal advice; license metadata leaves the
complete dependency/source closure unattested.

After the independent `verify-publication-evidence` job has reverified that
metadata artifact and the authenticated draft archive/manifest, it emits
`pgworkbench.release-external-driver-verification/v1` as a separate fact-only
summary. The summary carries no `status` or `passed` field; the CLI adapter
derives `draft_external_drivers=passed` only from its candidate binding and fixed
assurance contract. Its Actions artifact is still 90-day transport and must be
copied byte-for-byte to the durable URI supplied during attachment.

The read-only draft verifier also emits
`pgworkbench.release-asset-verification/v1` in `draft` mode after authenticating
the tag target, complete 16-asset set, checksums, manifest, SBOM contents, and
attestations. The fresh public verifier emits the same record in `published`
mode after independently observing `isDraft=false`, `isImmutable=true`, and the
same draft/public fingerprint. It then emits the self-contained
`pgworkbench.release-publication-verification/v1` record, embedding that public
asset verification. The mutating publisher emits neither record. These files
live inside the existing draft/public verification artifacts; Actions remains
transport-only, and offline attachment classifies durable presence and producer
authenticity as operator-asserted/unverified.

`macos-15` is selected because it is the current arm64 GitHub-hosted image. The
job still fails closed unless `uname -m` returns `arm64`. Runner availability
depends on the repository and GitHub plan. If GitHub cannot allocate that label, the
Darwin cell remains unqualified instead of being silently skipped. See the
[GitHub-hosted runner reference](https://docs.github.com/en/actions/reference/runners/github-hosted-runners).

The workflow can qualify either a source candidate or a published tag:

```bash
gh workflow run compatibility.yml
release_version="${PGWORKBENCH_RELEASE_VERSION:?export PGWORKBENCH_RELEASE_VERSION}"
gh workflow run compatibility.yml -f release_tag="v${release_version}"
```

When a release tag is supplied, every job checks the live GitHub Release state:
`draft` mode accepts only a draft and `published` mode accepts only a public
release. A mislabeled or concurrently changed release fails before extraction
or execution.

Published mode starts without a checkout. Each job downloads the matching
platform archive and checksum file, verifies its GitHub provenance attestation,
extracts it, and executes the declared cell through the downloaded binary. A
green workflow run covers only that commit and archive; the ledger remains
a declaration and is not rewritten into a historical pass claim.

Source mode also executes an immutable candidate binary, not `go run`: the
workflow embeds a non-development strict SemVer and the full `GITHUB_SHA`, then
requires Git `HEAD`, `GITHUB_SHA`, the binary identity, and every produced
`manifest.env` identity to agree. Aggregate release gates apply the same binding
to all native, Docker, quickstart, and utility runs before their evidence can be
accepted.

PostgreSQL source-tree checks are opt-in. Use the
`source-check` workflow manually, or run locally:

```bash
make source-plan SOURCE_WORKLOAD_SPEC=pg-source/check
PG_PATCHSET=chaos/master make source-plan SOURCE_WORKLOAD_SPEC=pg-source/check
PG_SOURCE_ACTION=plan make workload-run WORKLOAD_SPEC=pg-source/check
PG_SOURCE_ACTION=plan PG_PATCHSET=chaos/master make workload-run WORKLOAD_SPEC=pg-source/check
PG_SOURCE_ACTION=run make workload-run WORKLOAD_SPEC=pg-source/check
```

The manual workflow defaults to `PG_SOURCE_ACTION=plan` so a heavy source build
is never part of the default push or pull-request path.

Native `pg_upgrade` is also opt-in. The workload defaults to a dry plan:

```bash
make workload-run WORKLOAD_SPEC=topology/native-pg-upgrade
```

Set `PG_UPGRADE_ACTION=check` or `run` only with a `PG_UPGRADE_IMAGE` that
contains the required old and new PostgreSQL binary directories.

## Release Snapshot Workflow

The `release-snapshot` workflow first calls source compatibility, then runs two
sequential `make release-check` attempts. Each attempt
uses a separate job and therefore a fresh checkout and runner. Only then does it
build the release archives. It runs on tags matching `v*` and can also be
started manually:

```bash
release_version="${PGWORKBENCH_RELEASE_VERSION:?export PGWORKBENCH_RELEASE_VERSION}"
gh workflow run release-snapshot.yml --ref main -f version="$release_version"
```

A branch dispatch checks the changelog and stops after read-only candidate
verification. Check the run's head SHA against the intended commit. A manual
dispatch on a tag is rejected. Only a push of a `v*` tag can enter the
protected jobs. The rehearsal does not test their approvals or credentials.

The aggregate jobs run:

```bash
make release-check VERSION=<version>
```

Each aggregate job first builds one CLI with the release SemVer and full
candidate commit embedded through linker flags. `BUILD_COMMIT` must equal Git
`HEAD` and, in GitHub Actions, `GITHUB_SHA`. Any candidate run manifest with a
development, unknown, shortened, or mismatching engine identity fails the gate.

`build-snapshot` validates the deterministic SPDX 2.3 SBOM for each archive and
the release manifest binding those SBOMs to the archives, candidate commit, and
scenario pack. Its checkout does not persist credentials, and the job has only
`contents: read`. It exports a fixed set of ten unsigned files under an
attempt-qualified artifact name, plus the artifact ID, platform digest, and
canonical ten-file fingerprint. A second read-only job downloads that ID,
checks its REST name/digest/workflow-run/commit binding, and uses the downloaded
Linux binary to verify manifest and SBOM semantics.

The protected `release-publication` environment gates draft creation,
`seal-preventive-controls` and publication. Only `attest-and-create-draft`
combines repository write, attestation,
and OIDC permissions. It has no checkout, does not run repository scripts,
does not extract archives, and never executes the candidate binary. It
downloads the same immutable artifact ID, repeats static filename, digest,
manifest, SBOM, and tar-member checks with runner tools, verifies the preventive
repository controls, creates signed GitHub/Sigstore provenance and SBOM
attestations, and creates the fixed 16-asset draft as its final mutation. It
refuses to overwrite an existing release.

SBOM creation also verifies complete `go.mod`/`go.sum` coverage, retained license
digests, dependency package ordering, SPDX purls/licenses/relationship scopes,
and the binary's embedded Go build dependency closure. Current external Go
modules are test-only schema-gate dependencies; the release CLI binary has no
external Go modules, so the gate rejects any unlisted module that later becomes
runtime-linked.

While the release is still a draft, a clean job downloads all 16 assets and
extracts each platform package into an isolated root. The Linux/amd64 binary
verifies the release manifest and every SPDX document against its matching
package root. The job also checks the tag target, both checksum sets, provenance
for every bound subject, and all SBOM attestations. The workflow then runs
`compatibility` in `draft` mode from the downloaded archives.

The protected `draft-external-drivers` job uses the downloaded Linux archive on
GitHub's `ubuntu-24.04` hosted runner. Within the `release-external-drivers`
approval environment, a candidate helper acquires digest/size-pinned inputs,
creates curated runtime roots and a fresh loopback PostgreSQL 16 cluster,
prepares all three datasets, and runs bounded BenchBase, HammerDB, and sysbench
compatibility smokes. Each v2 execution artifact is verified locally and then
deleted with every acquired runtime and database byte. The Actions artifact
contains only candidate-bound JSON metadata and its checksum—never third-party
runtime, generated Tcl, source archives, logs, or full execution directories.
The read-only downstream job rehashes those sanitized summaries and candidate
registry identity. The gate makes no performance, comparability,
source-provenance, or complete host-dependency claim. Missing approval,
acquisition, preparation, execution, metadata, or cleanup evidence leaves the
release as a draft. See
[external-driver-runner.md](external-driver-runner.md); passing requires a live
tag run.

The protected publisher verifies the active `refs/tags/v*`
creation/update/deletion ruleset, an admin-reviewed current revision, and
immutable releases with a separate Administration-read credential. The
candidate-executing job receives only the resulting digest-bound control
artifact, never the administrative credential or a driver secret. A separate
read-only job verifies the metadata-only external-driver gate with the candidate
binary. After all checks succeed, the final static-only job enters
`release-publication`, downloads the bound artifact IDs, rehashes evidence,
re-queries both preventive controls, compares the draft fingerprint, and
publishes the unchanged asset set as its final command. It has no checkout and
never extracts or executes candidate bytes.

A subsequent clean `public-verify` job requires the release to be immutable,
verifies its release attestation, downloads and authenticates all 16 public
assets, and compares their complete fingerprint with the verified draft. Only
then does the workflow call all seven compatibility cells again in `published`
mode. A failure in either public gate cannot undo publication: the release
exists, but v1/adoption stays `NO-GO`. Neither compatibility mode closes the
external-user adoption gates in `v1-completion-contract.md`; durable evidence
indexing is documented in [`release-evidence.md`](release-evidence.md).
