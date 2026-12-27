# Release

Release artifacts are built from the Go CLI and written under ignored
`generated/release/`. Release notes live in [../CHANGELOG.md](../CHANGELOG.md),
and the active milestone is described in [roadmap.md](roadmap.md).

## v0.2 candidate

Run [`make release-setup-check`](release-setup-check.md) before creating a
tag to identify missing GitHub controls. This read-only check neither grants
publication authority nor replaces the protected workflow's own checks.

Before creating the candidate commit, run the source/runtime checks:

```bash
make check
make native-test
make test

PGWORKBENCH_RUNTIME=docker ENV_FILE=.env.example \
MATRIX_PROFILE_SIZES=medium MATRIX_REPEATS=3 \
  make matrix-run MATRIX_SPEC=massive-dml-strategy
```

After committing those bytes, build one candidate binary and run the
immutable-candidate gates from a fresh detached worktree with no prior ignored
or generated state. Do not reuse a development checkout: an old `.env`, `runs/`,
`generated/`, or `.tmp/` tree can otherwise alter or contaminate the evidence.
`candidate-preflight`, and therefore `release-check`, reject a dirty worktree.
They also require the stable Go patch recorded in `.go-version`; the same
pin is used by every GitHub build job. Supplying the candidate binary to both
the manual matrix and `release-check` keeps generated manifests bound to the
candidate SemVer and commit instead of `dev`/`unknown`. Before running the
block, set `PGWORKBENCH_RELEASE_DOCKER_HOST` to the local daemon's `unix://`
socket and `PGWORKBENCH_RELEASE_COMPOSE_PLUGIN` to an absolute,
executable Docker Compose plugin. Execute the whole block with Bash 4 or newer;
the block stages only that plugin into an otherwise empty Docker CLI
configuration. For the current candidate, export
`PGWORKBENCH_RELEASE_VERSION=0.2.7` before running it:

```bash
if [[ -z "${BASH_VERSION:-}" || "${BASH_VERSINFO[0]:-0}" -lt 4 ]]; then
  echo "This release block requires Bash 4 or newer" >&2
  return 2 2>/dev/null || exit 2
fi
set -euo pipefail

release_version="${PGWORKBENCH_RELEASE_VERSION:?export PGWORKBENCH_RELEASE_VERSION, for example 0.2.7}"
[[ "$release_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
go_command="${PGWORKBENCH_GO:-go}"
go_bin="$(command -v "$go_command")"
case "$go_bin" in
  /*) ;;
  *) echo 'Go must resolve to an absolute executable path' >&2; exit 2 ;;
esac
test -n "$go_bin" && test -x "$go_bin"
go_bindir="$(cd -P "${go_bin%/*}" && pwd)"
go_bin="$go_bindir/${go_bin##*/}"
native_bindir_input="${PGWORKBENCH_NATIVE_BINDIR:?set native PostgreSQL bindir}"
native_bindir="$(cd -P "$native_bindir_input" && pwd)"
docker_host="${PGWORKBENCH_RELEASE_DOCKER_HOST:?set explicit local unix:// Docker socket}"
case "$docker_host" in
  unix:///*) ;;
  *) echo 'release Docker host must be a local unix:// socket' >&2; exit 2 ;;
esac
test -S "${docker_host#unix://}"
compose_plugin_input="${PGWORKBENCH_RELEASE_COMPOSE_PLUGIN:?set absolute Docker Compose plugin}"
case "$compose_plugin_input" in
  /*) ;;
  *) echo 'Docker Compose plugin path must be absolute' >&2; exit 2 ;;
esac
test -x "$compose_plugin_input"
compose_plugin_dir="$(cd -P "${compose_plugin_input%/*}" && pwd)"
compose_plugin="$compose_plugin_dir/${compose_plugin_input##*/}"
release_path="$go_bindir:$native_bindir:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin"
release_tmp="$(cd -P /tmp && pwd)"
release_common_env=(
  "PATH=$release_path"
  "TMPDIR=$release_tmp"
  "USER=${USER:-pgworkbench}"
  "LOGNAME=${LOGNAME:-${USER:-pgworkbench}}"
  LANG=C LC_ALL=C TZ=UTC
  GOENV=off GOWORK=off GOFLAGS= GOTOOLCHAIN=local GOTELEMETRY=off
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
  GIT_CONFIG_COUNT=2
  GIT_CONFIG_KEY_0=core.hooksPath GIT_CONFIG_VALUE_0=/dev/null
  GIT_CONFIG_KEY_1=core.autocrlf GIT_CONFIG_VALUE_1=false
)
bootstrap_env=(env -i "HOME=$release_tmp" "${release_common_env[@]}")

candidate_sha="$("${bootstrap_env[@]}" git rev-parse HEAD)"
candidate_parent="$("${bootstrap_env[@]}" mktemp -d "$release_tmp/pgworkbench-v${release_version}.XXXXXX")"
candidate_parent_hash="$("${bootstrap_env[@]}" git hash-object --stdin <<<"$candidate_parent")"
[[ "$candidate_parent_hash" =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]]
candidate_nonce="${candidate_parent_hash:0:16}"
candidate_checkout="$candidate_parent/pgworkbench-${candidate_sha:0:12}-${candidate_nonce}"
release_home="$candidate_parent/home"
docker_config="$release_home/.docker"
"${bootstrap_env[@]}" mkdir -p "$docker_config/cli-plugins"
"${bootstrap_env[@]}" install -m 0755 \
  "$compose_plugin" "$docker_config/cli-plugins/docker-compose"
"${bootstrap_env[@]}" docker --config "$docker_config" context create \
  pgworkbench-release --description 'pgworkbench release candidate' \
  --docker "host=$docker_host"
"${bootstrap_env[@]}" docker --config "$docker_config" context use pgworkbench-release
release_env=(
  env -i "HOME=$release_home" "${release_common_env[@]}"
  "GOCACHE=$candidate_checkout/.tmp/go-cache"
  "GOMODCACHE=$candidate_checkout/.tmp/go-mod-cache"
)
"${release_env[@]}" git worktree add --detach "$candidate_checkout" "$candidate_sha"
cd -P "$candidate_checkout"
release_project="${candidate_checkout##*/}"
for path in .env runs generated .tmp; do test ! -e "$path"; done
test "$("${release_env[@]}" jq -er '.version' pgworkbench-pack.json)" = "$release_version"

"${release_env[@]}" bash -c '(( BASH_VERSINFO[0] >= 4 ))'
release_port_names=(
  POSTGRES_PORT
  POSTGRES_REPLICA_PORT
  POSTGRES_LOGICAL_SUBSCRIBER_PORT
  PGBOUNCER_PORT
  POSTGRES_UPGRADE_OLD_PORT
  POSTGRES_UPGRADE_NEW_PORT
)
mapfile -t release_port_env < <("${release_env[@]}" ./scripts/assign_test_ports.sh)
test "${#release_port_env[@]}" -eq "${#release_port_names[@]}"
release_port_values=()
for name in "${release_port_names[@]}"; do
  value=""
  matches=0
  for assignment in "${release_port_env[@]}"; do
    if [[ "$assignment" == "$name="* ]]; then
      value="${assignment#*=}"
      matches=$((matches + 1))
    fi
  done
  test "$matches" -eq 1
  [[ "$value" =~ ^[0-9]+$ ]]
  (( value >= 1024 && value <= 65535 ))
  for existing in "${release_port_values[@]}"; do test "$value" != "$existing"; done
  release_port_values+=("$value")
  release_env+=("$name=$value")
done
test "$("${release_env[@]}" docker context inspect --format '{{.Endpoints.docker.Host}}')" = "$docker_host"
"${release_env[@]}" docker compose version >/dev/null
"${release_env[@]}" docker info >/dev/null
if ! release_compose_config="$("${release_env[@]}" docker compose --env-file .env.example --profile '*' \
  config --format json)"; then
  exit 1
fi
"${release_env[@]}" jq -e \
  --arg project "$release_project" \
  --arg postgres "${release_port_values[0]}" \
  --arg replica "${release_port_values[1]}" \
  --arg logical "${release_port_values[2]}" \
  --arg pgbouncer "${release_port_values[3]}" \
  --arg old "${release_port_values[4]}" \
  --arg new "${release_port_values[5]}" '
    def published($service; $port):
      (.services[$service].ports | length) == 1 and
      (.services[$service].ports[0] |
        .host_ip == "127.0.0.1" and
        (.published | tostring) == $port and
        (.target | tostring) == "5432");
    .name == $project and
    all(.services[]; (.container_name? // "") == "") and
    published("postgres"; $postgres) and
    published("replica"; $replica) and
    published("logical-subscriber"; $logical) and
    published("pgbouncer"; $pgbouncer) and
    published("postgres-old"; $old) and
    published("postgres-new"; $new)
  ' <<<"$release_compose_config" >/dev/null

assert_release_project_absent() {
  local resources
  resources="$("${release_env[@]}" docker ps -aq \
    --filter "label=com.docker.compose.project=$release_project")" || return 1
  test -z "$resources" || return 1
  resources="$("${release_env[@]}" docker volume ls -q \
    --filter "label=com.docker.compose.project=$release_project")" || return 1
  test -z "$resources" || return 1
  resources="$("${release_env[@]}" docker network ls -q \
    --filter "label=com.docker.compose.project=$release_project")" || return 1
  test -z "$resources" || return 1
}
report_release_project_resources() {
  echo "Candidate Compose resources still present for project $release_project:" >&2
  "${release_env[@]}" docker ps -a \
    --filter "label=com.docker.compose.project=$release_project" >&2 || true
  "${release_env[@]}" docker volume ls \
    --filter "label=com.docker.compose.project=$release_project" >&2 || true
  "${release_env[@]}" docker network ls \
    --filter "label=com.docker.compose.project=$release_project" >&2 || true
}
cleanup_release_compose_best_effort() {
  if ! "${release_env[@]}" docker compose --env-file .env.example \
    --profile replica --profile logical --profile pgbouncer \
    --profile upgrade --profile workload \
    down --volumes --remove-orphans >/dev/null 2>&1; then
    echo "WARNING: candidate Compose cleanup failed" >&2
    report_release_project_resources
    return
  fi
  if ! assert_release_project_absent; then
    echo "WARNING: candidate Compose cleanup left project-scoped resources" >&2
    report_release_project_resources
  fi
}
if ! assert_release_project_absent; then
  echo "Candidate Compose project is not absent or could not be inspected" >&2
  report_release_project_resources
  exit 1
fi
trap cleanup_release_compose_best_effort EXIT

candidate_bin="$PWD/.tmp/release-candidate/pgworkbench"
matrix_run_id="v${release_version}-massive-dml-${candidate_sha:0:12}"
matrix_dir="$PWD/runs/matrices/$matrix_run_id"

"${release_env[@]}" PGWORKBENCH_GO="$go_bin" \
  ./scripts/build_candidate_binary.sh "$release_version" "$candidate_sha" "$candidate_bin"

"${release_env[@]}" make candidate-preflight \
  VERSION="$release_version" BUILD_COMMIT="$candidate_sha" GO="$go_bin"

"${release_env[@]}" \
PGWORKBENCH_BIN="$candidate_bin" PGWORKBENCH_RUNTIME=docker \
ENV_FILE=.env.example MATRIX_RUN_ID="$matrix_run_id" \
MATRIX_PROFILE_SIZES=medium MATRIX_REPEATS=3 \
  make matrix-run MATRIX_SPEC=massive-dml-strategy

"${release_env[@]}" PGWORKBENCH_CLI="$candidate_bin" \
  make matrix-candidate-verify \
  MATRIX_RUN="$matrix_dir" MATRIX_EXPECTED_RUNS=9 \
  VERSION="$release_version" BUILD_COMMIT="$candidate_sha"

"${release_env[@]}" \
PGWORKBENCH_BIN="$candidate_bin" PGWORKBENCH_RUNTIME=docker \
ENV_FILE=.env.example \
  make release-check \
    VERSION="$release_version" BUILD_COMMIT="$candidate_sha" GO="$go_bin" \
    PGWORKBENCH_CLI="$candidate_bin" \
    PGWORKBENCH_NATIVE_BINDIR="$native_bindir"

"${release_env[@]}" docker compose --env-file .env.example \
  --profile replica --profile logical --profile pgbouncer \
  --profile upgrade --profile workload \
  down --volumes --remove-orphans
assert_release_project_absent
trap - EXIT
```

The inherited `USER` and `LOGNAME` values are process bootstrap only and remain
outside the experiment evidence claim. `HOME` and Go caches are private to the
candidate. `candidate-preflight` enforces the pinned Go patch after the
executable has been resolved to an absolute path. `PATH` contains that Go
directory, the configured native PostgreSQL bindir, and a fixed set of host tool
locations; `TMPDIR` resolves to the physical `/tmp` path.

Docker uses the configured local socket and a candidate-private CLI context
containing only the selected Compose plugin. The user's context, credential
store, and other plugins are excluded. A checkout name derived from the commit
and temporary path becomes the Compose project name, isolating concurrent runs
of the same candidate. The matrix and release gates share dynamically allocated
loopback ports. Cleanup selects resources by the project label, never by a fixed
container name.

The gate disables persistent Go state, ambient build flags, system/global Git
configuration, checkout hooks, and automatic CRLF conversion. It removes all
workbench, PostgreSQL, profile, workload, and experiment controls before
reintroducing only the values shown above.

If merging the pull request creates a different commit SHA, create another
fresh detached worktree, rebuild the binary, and repeat this block for that
final `main` commit before tagging. Do not reuse the candidate evidence root.
Manual matrix evidence counts for the release only when every run and the
verifier binary name the same SemVer and commit that the tag will reference.
Keep the detached worktree until its evidence has been copied into the durable
release index.

Verify every matrix row and release archive:

```bash
release_version="${PGWORKBENCH_RELEASE_VERSION:?export PGWORKBENCH_RELEASE_VERSION}"
make experiment-summary SUMMARY_INPUT="$matrix_dir"
make scan-artifacts
make privacy-scan
cd generated/release && shasum -a 256 -c "pgworkbench-${release_version}-SHA256SUMS.txt"
```

Each archive contains the binary and complete scenario pack. `release-smoke`
extracts the current-platform archive outside the checkout and runs version,
pack validation, experiment planning, a real isolated-native experiment, a
real native pgbench smoke series, and relocated bundle verification. On
macOS it also exercises [SQL handoff and replay](ci.md) using the unpacked
binary without Go or Git on PATH.

Archive availability and runtime support are separate contracts. The
machine-readable [`compatibility/matrix.json`](../compatibility/matrix.json)
classifies Linux/amd64 and Darwin/arm64 as `runtime-gated`, requiring downloaded
archives to execute their compatibility cells on those platforms before
release. Darwin/amd64 and Linux/arm64 are `compile-package-only`: they require
cross-compilation, deterministic packaging, checksum, SBOM, provenance, and
clean-download gates but no runtime cell. The static ledger records these
requirements, not their outcome. Do not advertise the latter two archives as
runtime-supported until real execution cells are added and pass.

## Candidate to release

1. Finalize the dated `v<version>` changelog heading, then commit and push the
   complete candidate bytes and open or update its pull request. A release-branch
   push alone does not trigger the required workflows.
2. Require the pull-request `check` and source-mode `compatibility` workflows to
   pass, review the candidate diff, and merge it into `main`. Pull-request jobs
   test
   GitHub's synthetic merge commit; their green result alone is not authority to
   tag the release-branch HEAD.
3. Require both workflows to pass again from the `push` event on the resulting
   `main` commit. Verify their `headSha` equals the intended candidate SHA.
   Any later edit, including release-note text, creates a new candidate and
   requires every commit-bound gate again.
4. Before consuming the version tag, optionally dispatch `release-snapshot.yml`
   on that `main` commit with `version=<version>`. The untagged path runs source
   compatibility, both aggregate attempts, snapshot construction, and read-only
   candidate verification without entering publication jobs; verify its
   `headSha` before continuing.
5. Tag that unchanged green `main` commit.
6. Push the tag and require the GitHub `release-snapshot` workflow to pass.
7. Require both sequential clean-checkout aggregate attempts to pass before
   `build-snapshot` creates its fixed ten-file unsigned artifact. Require the
   separate read-only verifier to bind its ID, digest, producer run/commit, and
   fingerprint and to validate manifest/SBOM semantics from the downloaded
   Linux binary.
8. Approve the tag-only `attest-and-create-draft` deployment in the protected
   `release-publication` environment. It must statically reverify the bound
   artifact without checking out or executing candidate code, verify tag
   creation/update/deletion and immutable-release controls, sign the bytes, and
   create the draft as its final mutation. Verify that the draft GitHub Release
   contains every archive, the release
   manifest, both checksum files, four SPDX SBOMs, one provenance bundle, and
   four SBOM-attestation bundles.
9. Require the clean draft-download verification and all declared
   `runtime-gated` release-artifact compatibility cells to pass. The
   `compile-package-only` Darwin/amd64 and Linux/arm64 archives remain outside
   runtime-support claims.
10. Require `draft-external-drivers` to execute the pinned BenchBase, HammerDB,
   and sysbench adapters from the downloaded draft binary on the protected
   GitHub-hosted `ubuntu-24.04` release-smoke job. It locally verifies all three
   contract-v2 closed runtime-closure artifacts, uploads only sanitized bound
   metadata, and deletes all third-party/runtime/database bytes.
   Only the final `publish-release` job may change the verified draft to a
   public release.
11. Require the clean `public-verify` job to observe an immutable public release,
   verify its release attestation, download/authenticate all 16 assets, and
   match their fingerprint to the verified draft.
12. Require all seven compatibility cells to pass again from those published
    archives. A public release with a failed post-publication gate exists but is
    `NO-GO` for v1/adoption claims.
    For a transient post-publication failure, use
    `gh run rerun <run-id> --failed` by default. A targeted
    `gh run rerun <run-id> --job <job-database-id>` is also safe only when the
    selected job is `public-verify` or one of the published-archive
    compatibility jobs; GitHub reruns that job and its dependants, not its
    publication ancestors. Never target `publish-release`, any draft/source
    gate, or rerun the complete workflow after publication: those paths reach
    intentional existing-release/draft-state guards.
13. Copy all outputs into the durable release-specific index described in
    [release-evidence.md](release-evidence.md); Actions retention is not the
    evidence archive.
14. Run the remaining adoption gates from
   [v1-completion-contract.md](v1-completion-contract.md) before a v1 claim.

Do not tag from an uncommitted worktree, and do not archive the standalone lab
before the pinned workbench release is reachable.

## Release supply-chain artifacts

The read-only release builder creates one deterministic SPDX 2.3 SBOM for each
of the four archives. A deterministic release manifest binds their names,
sizes, SHA-256 digests, candidate commit, embedded Go toolchain, and scenario
pack. All four binaries must report the pinned stable Go patch. The builder
exports ten unsigned files under an attempt-qualified Actions artifact: four
archives, four SBOMs, one archive checksum file, and one manifest. A separate
read-only job downloads that artifact ID and verifies its contents. The
protected tag-only publisher then uses the same ID and `actions/attest` to sign
provenance for the archives, checksum file, and manifest, plus one SBOM
attestation per archive. The Sigstore bundles are retained both as release
assets and in GitHub's attestation service.

Each SBOM has one file-analyzed root package covering every archive file and a
package verification code derived only from that root file inventory. The
checked-in `third_party/go-modules.json` must match `go.mod`, `go.sum`,
and retained upstream license bytes before SBOM creation. Its current modules
are source-pack schema-gate dependencies represented as dependency-package
`TEST_DEPENDENCY_OF` relationships with SPDX licenses and Go package URLs;
they are not described as runtime-linked. Runtime module relationships are
derived separately and fail closed against the embedded Go build information
in the packaged `pgworkbench` binary. The current candidate's runtime set is empty.

Standalone SBOM verification must use the extracted package root; validating
the document alone does not satisfy the release gate:

```sh
release_version="${PGWORKBENCH_RELEASE_VERSION:?export PGWORKBENCH_RELEASE_VERSION}"
pgworkbench release sbom verify \
  --package-root "extracted/pgworkbench-${release_version}-linux-amd64" \
  "pgworkbench-${release_version}-linux-amd64.spdx.json"
```

The release uses a fixed 16-file asset set:

- four `.tar.gz` archives;
- one archive `SHA256SUMS` and one metadata `SHA256SUMS` file;
- one `release-manifest.json` binding the archives and SBOMs;
- four `.spdx.json` SBOMs;
- one provenance and four SBOM `.sigstore.json` bundles.

The metadata checksum file covers the release manifest, all four SPDX
documents, and all five downloaded Sigstore bundles.

The tag workflow refuses to replace an existing GitHub Release. The job that
builds and executes candidate code has no repository-write, attestation, or
OIDC permission and does not persist checkout credentials. The protected
`attest-and-create-draft` job has publication capabilities but no checkout; it
never extracts or executes candidate bytes. Static inventory, hash, JSON, and
tar-listing checks precede signing and creation of the fixed 16-asset draft.

While the release remains a draft, clean-download verification runs every
release compatibility cell and advertised pinned external-driver adapter. After
all three gates succeed, the final job compares asset IDs, names, sizes, and
GitHub-computed SHA-256 digests with the verified inventory and makes the same
draft public. GitHub drafts are mutable, so this comparison and the refusal to
use `--clobber` are part of the gate. A clean public job then requires
`isImmutable=true`, verifies the release attestation, and confirms the 16-asset
fingerprint. A failed draft requires a maintainer decision; a failed public gate
leaves an existing release but no v1/adoption `GO`.

GitHub artifact attestations are available on all current plans for public
repositories, but private/internal repositories outside GitHub Enterprise Cloud
cannot use them. If the repository does not have attestation access, publication
remains `NO-GO`; do not weaken or skip the signed-metadata gate. See GitHub's
[artifact-attestation documentation](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations).

The tag workflow verifies the draft assets in a new clean job with:

```bash
sha256sum -c pgworkbench-<version>-SHA256SUMS.txt
sha256sum -c pgworkbench-<version>-METADATA-SHA256SUMS.txt
pgworkbench release manifest verify --release-dir . \
  --manifest pgworkbench-<version>-release-manifest.json
gh attestation verify pgworkbench-<version>-linux-amd64.tar.gz -R OWNER/REPO
gh attestation verify pgworkbench-<version>-linux-amd64.tar.gz -R OWNER/REPO \
  --predicate-type https://spdx.dev/Document/v2.3
```

It verifies every SPDX document with the downloaded Linux/amd64 binary, repeats
the SBOM-attestation checks for every platform, verifies provenance for all four
archives, the archive checksum file, and the release manifest, and subsequently
runs the compatibility workflow from downloaded release archives. The
release remains a draft throughout those gates and becomes public only after
they succeed.

Verification binds each attestation to the tag commit and ref, and checks both
GitHub's attestation service and the downloaded Sigstore bundle files. The
provenance and SBOM-attestation checks are the trust bootstrap: they run before
any archive is extracted or any downloaded binary is executed. Checksums and
the manifest then verify completeness and semantic archive/SBOM consistency.

### Protected publication gates

`attest-and-create-draft` requires a protected `release-publication`
environment restricted to selected `v*` tags and an administrator reviewer.
That environment supplies the Administration-read credential and
ruleset-review variables listed below. A manual `workflow_dispatch` never
enters this environment and is build/verification only.

`draft-external-drivers` uses real drivers instead of the bounded fake producers
from local contract tests. It runs on GitHub's `ubuntu-24.04` hosted label
behind the protected `release-external-drivers` approval environment. The job
has only `actions`, `attestations`, and `contents` read permissions. It receives
no driver password, pre-provisioned runtime path, administration token, or
ruleset-review variable. Candidate provisioning and execution receive no
write/admin token. Configure this environment with a required reviewer,
self-review prevention, and the selected `v*` tag deployment policy; the YAML
reference alone does not configure those repository-side protections.
Candidate and upstream code run under a dedicated unprivileged UID and a
credential-free environment, without GitHub command-file, artifact, cache,
write, or administration credentials.

The workflow installs PostgreSQL 16/build prerequisites, stops the distro
service, and rejects an existing server on numeric loopback. The downloaded
candidate's helper then acquires all six digest/size-pinned archives,
builds curated roots with 28 BenchBase, one HammerDB, and three sysbench files,
and creates an owned PostgreSQL 16 cluster with fresh loopback-only trust
authentication. Acquisition identities, archive safety checks, runtime
layouts, and claim limits are in
[external-driver-runner.md](external-driver-runner.md).

The protected `release-publication` environment is the preventive-control and
repository-mutation boundary. It must require administrator review and expose
the dedicated `PGWORKBENCH_ADMIN_READ_TOKEN` secret: a repository-scoped
fine-grained PAT or GitHub App token with only `Administration: read`. It is used solely for
`GET /repos/{owner}/{repo}/immutable-releases`; publication continues to use a
separate `github.token`. The environment also supplies the administrator-signed
bypass-review reference, digest, reviewer, review time, ruleset ID, and
ruleset `updated_at` through the
`PGWORKBENCH_TAG_RULESET_ADMIN_REVIEW_*`/`PGWORKBENCH_TAG_RULESET_ADMIN_REVIEWED_*`
variables. Both draft creation and final publication deployments use that
environment. `release-external-drivers` consumes the
digest-bound control artifact and does not receive the administrative token,
review variables, driver secrets, or runtime variables. See
[release-evidence.md](release-evidence.md) for field names, formats, and claim
limits.

The helper prepares all three datasets in that fresh cluster: BenchBase TPC-C
at scale factor 1, HammerDB PostgreSQL TPROC-C at 20 warehouses/4 build VUs,
and one 10000-row sysbench table. Release execution uses bounded configs:
BenchBase 1 terminal for 15 seconds, HammerDB 1-minute ramp plus 2-minute run
with 4 VUs and 1M iterations, and sysbench 4 threads for 60 seconds. The
100-warehouse/32-VU HammerDB config remains a manual descriptive study and is
not silently substituted into this release smoke. Preparation postconditions,
config digests, host identity, acquisition digests, and runtime inventories are
bound into the gate metadata. They do not establish benchmark fairness or
performance qualification.

The job authenticates and extracts the draft Linux archive, checks its embedded
version and full candidate commit, and uses only that downloaded `pgworkbench`
binary for the three executions and independent verifications. The advertised
registry must contain all and only those three drivers, so a newly advertised
adapter cannot bypass the gate. `gate.json`
binds each locally verified execution summary as well as the acquisition,
runtime, dataset, host, external config, draft archive, candidate, tag, and
16-asset fingerprint digests. Full execution directories and every third-party
runtime byte stay in runner-temporary storage and are deleted on every outcome.
The Actions artifact is a nine-JSON metadata allowlist inside
`metadata-only.tar.gz`; failure upload is limited to `failure.json` and
contains no candidate-produced provisioning JSON. The separate read-only
`verify-publication-evidence` job rehashes those sanitized records, downloads
and authenticates the draft archive again, and checks its binary/registry
identity. It cannot rerun the closed execution verifier after the licensed
runtime bytes have been destroyed. The final protected publisher consumes those
artifact IDs and digests, performs only static
hash/control/fingerprint checks, and changes the draft state as its final
command. Missing hosted capacity, approval, acquisition, dataset preparation,
real-driver execution, metadata, or cleanup therefore leaves publication
`NO-GO`. The same is true if the active
`refs/tags/v*` creation/update/deletion ruleset, current bypass review, or
immutable-release setting cannot be proven both during preflight and directly
before the final state transition.

This proves adapter compatibility only. It does not attest external binary
provenance or establish benchmark comparability, source-to-binary provenance,
TPC compliance, or performance. The metadata records reviewed driver license
expressions, not the complete dependency license/source closure. Metadata-only
transport neither enables runtime replay nor authorizes redistribution of
upstream bytes; it is a technical compliance boundary, not legal advice.

The publication requirement closes only when candidate-bound gate artifacts
are copied into the durable release evidence index.

## What `make release-check` covers

- `make doctor`
- `make check`
- `make native-test`
- `make quickstart`
- `make test`
- `make scan-artifacts`
- `make scan-artifacts-go`
- `make pgworkbench`
- `make privacy-scan`
- `make release-smoke`

`make check` also exercises benchmark phase/preflight contracts, strict parsers,
the import CLI, and synthetic deterministic/tamper suites for series, history,
campaign, import, A/B, the PostgreSQL sampler, and pgdrill baseline provenance.
Qualified-host, publication, and adoption checks remain separate gates.

When Docker daemon access is unavailable, use
`make doctor DOCTOR_FLAGS=--skip-docker-daemon` only for prerequisite triage. A
tag still waits for a full Docker-backed local gate or a green GitHub `check`.

## Versioning

Use `0.x` versions while public contracts are settling. Every version bump must
have a changelog entry, green spec-doc drift checks, a successful local release
snapshot, complete checksums and SBOMs, signed provenance, and green tag
workflows. Workflow code creates the gates; only a successful run for the
tagged commit produces release evidence.
