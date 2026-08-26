# Assurance Boundary

A passed workbench result means that the recorded experiment completed its
workload, strict assertions, and failure scan against the recorded disposable
runtime, using the recorded scenario-pack and spec digests. Verification means
that the required artifact files and their recorded content remain internally
consistent.

The top-level experiment spec is a runner-owned byte snapshot: planning,
validation, result identity, shell sourcing, and captured provenance all use
that snapshot, with digest checks before and after shell evaluation. This does
not snapshot every referenced workload, dataset, hook, executable, or runtime
dependency, and trusted scenario shell still has the user's normal filesystem
and network authority; the control is evidence binding, not a process or
filesystem sandbox.

The pgbench producer executes retained typed protocol inputs and also records
the complete configured scenario-pack inventory. It validates that full pack
before reservation, before and after every trial, and again before series
finalization. Persistent boundary drift invalidates all recorded trials. A pack
file changed and restored entirely inside one trial remains outside this check.
Operation benchmarks likewise execute from the live workspace: their retained
static-input closure is checked before and after each linked run, while a
transient change-and-revert inside that window remains outside the claim.
Neither contract describes its live input tree as an immutable execution
sandbox.

An operation run narrows ambient process influence by starting each linked
experiment from a small runner-owned protocol environment and passing
`.env.example` to Compose without sourcing it in the host shell; the private
`.env` and runtime/output roots cannot enter its bounded input closure. The
conventional inherited `PATH` and other process-bootstrap values remain
unattested. That closure is capped at 1,024 files and 64 MiB and is independently
rebuilt from the retained capsule. These controls do not isolate filesystem,
network, kernel, dynamic-library, or subprocess behavior and do not make
trusted scenario shell code safe to execute.

Operation evidence retains the exact `pgworkbench` executable bytes and, for a
native run, identity snapshots of seven selected PostgreSQL executables. The
live files are checked before and after each trial. This detects persistent
byte drift at those boundaries; it is not source/build provenance, dependency
closure, code signing, or host attestation. The native snapshot is not promised
to run after relocation.

Any passed run using a versioned manifest also records the producer
OS/architecture, a named fingerprint target, and that target's live PostgreSQL
`server_version_num`/derived major. `multi-version-upgrade` names only its
`upgrade-new` destination here, not the old and new version pair. The
fingerprint is a runtime observation; it supplies no host or server
authentication, performance evidence, or support declaration. An early failed
run may record it as unavailable when PostgreSQL never became queryable.

Across these contracts, the assurance boundary excludes:

- safety on a production database;
- representative throughput, latency, sizing, or a universal tuning choice;
- correctness for another PostgreSQL major, OS, architecture, topology, pack,
  dataset size, or runtime backend;
- absence of failures that the scenario did not observe;
- backup validity, restore completeness, PITR correctness, RPO, RTO, or SLA;
- authenticity of an unsigned artifact or integrity of the machine that
  produced it.

For operation bundles, the closed inventory binds linked runs to the canonical
series location. The inventory is unsigned and self-signed, so recomputing the
content and inventory can produce a different internally consistent bundle.
Publisher authenticity requires an external signature, trusted digest, or
release provenance.

Shell hooks are trusted code from the selected scenario pack. Pack validation
provides deterministic identity and path safety; it is not a sandbox or a code
signature. Review untrusted packs before execution.

The native external-driver envelope invokes trusted caller-selected files
through an adapter-owned fixed argv and minimal environment. It bounds the
process group and output, and rejects retained secret bytes, symlinked required
paths, and overwrite destinations, but provides no process sandbox. Execution
contract v2 first stages an adapter-selected runtime closure below
`inputs/runtime/`, normalizes its retained file modes, and binds a sorted
path/digest/size/mode inventory plus a canonical tree digest. Verification
independently reconstructs the BenchBase manifest/JAR/plugin closure, the exact
one-file HammerDB launcher root, or the sysbench
executable/workload/common-Lua closure. The staged tree is rehashed before and
after execution and during relocated verification.

`driver_runtime_closure_attested=true` covers only that staged tree. BenchBase
still uses an external Java executable whose bytes are retained and checked
before and after the run; the JRE tree is outside the closure. HammerDB and
sysbench use their staged launchers, while the dynamic loader, libc, libz,
libpq, OpenSSL, libaio, kernel, and other host dependencies remain ambient.
The artifact therefore requires `host_runtime_dependencies_attested=false`.
Because the closure does not link an executable or JAR to the registry's pinned
source, `source_to_binary_attested=false` also remains mandatory.

Before execution the guard requires an explicit operator acknowledgement, an
exactly numeric-loopback config host, and a non-system database. BenchBase JDBC
target extraction is fail-closed. The acknowledgement and extracted endpoint
are integrity-bound and independently re-derived. Database identity, ownership,
and disposability remain operator assertions, and no remote-target override
exists. Schema preparation, scale, resource isolation, and workload fairness
also fall outside the runtime closure.

HammerDB's adapter-generated Tcl, exact `vurun` job-id binding, one saved public
report, and strict normalization are verified, but the public report does not
expose every generated execution setting and has no exhaustive error channel.
Password bytes are ephemeral and forbidden from retained evidence; native
processes still run outside a credential sandbox. The artifact remains a
descriptive external single trial and cannot become a pgbench series, A/B
decision, TPC, or cross-system evidence. Protected-runner provisioning and its
additional limits are specified in
[external-driver-runner.md](external-driver-runner.md). That specification
describes the gate; only verified candidate-bound artifacts from a successful
protected run are live release-gate evidence.

The native backend owns and manages a dedicated workbench `PGDATA`. The general
experiment runner accepts no arbitrary external target. It checks the primary
and every topology-specific endpoint before creating a run, requires loopback
addresses, and rejects both non-local and system-database override capabilities
even when the generic utility guard would allow them. Utilities that inspect
external systems need a separate, explicit contract and must not reuse the
disposable-runtime safety claim.

An explicitly selected benchmark protocol v2 adds four independently
re-derived, run/protocol/trial-bound control records: PostgreSQL shared-buffer
residency for exact relations, runner-managed database/WAL statistics resets,
regular-grid PostgreSQL sampler duty-cycle calibration, and Docker
single-container CPU/memory enforcement. A satisfied record means only that
its bounded raw source, phase window, declared threshold, and derived status
agree. Coverage ends at the recorded source and container: OS page-cache state,
a genuinely cold cache, privileged-host honesty, dedicated hardware, ambient
interference, and enforcement elsewhere remain unobserved. The records are
unsigned; their SHA-256 digests provide content integrity. Native benchmark
runs therefore support only the v2 `unbounded` resource mode, and
runner-enforced budgets fail closed instead of becoming declarations.
The normalized PostgreSQL sampler summary enforces an explicit maximum gap of
two declared intervals. In calibrated v2 mode, every regular metrics row must
also correlate with its exact monotonic-grid timing row; one untimed terminal
boundary row is allowed. A proven runner-managed reset may split only the
matching database or WAL counters at its recorded timestamp. The summed
segments omit unobservable work between the last pre-reset sample and reset,
so they are descriptive lower bounds rather than complete attribution.

Counterbalanced A/A v1 runs one unchanged benchmark plan through two fresh
role-specific series in the fixed `AB,BA,...` schedule. It requires strict
before/after qualification bookends and stable, equal effective `pg_settings`,
then independently reconstructs blocks and recomputes the paired interval,
interval width, dispersion, order contrast, time trend, and missingness. These
observations are diagnostic only. A completed run, narrow interval, or exact
zero supplies no universal-equivalence claim, acceptable-noise threshold,
qualification for a later A/B design, or `GO` authorization. The `conclusion`
field remains `diagnostic-only`.

The A/A bookends are unsigned operator records. They bind passage of one fixed
policy and one stable recorded host class around the run; physical host
identity, exclusive ownership, continuous absence of interference, and
collection provenance remain outside their scope.

Counterbalanced A/B protocol v3 additionally records only the `pg_settings`
rows named by the union of assignments in the two snapshotted configuration
files. The verifier re-parses that bounded raw source, binds it to the prepare
phase, and requires stable effective rows, one server version, no pending
restart, and at least one cross-arm `setting` plus `unit` difference. This
prevents comment-only, spelling-only, or unapplied configuration changes from
supporting a performance verdict. Other configuration sources, changes outside
the observed rows, and causal attribution remain outside this bounded record.
Likely credential-, connection-string-, secret-, token-, passphrase-, and
command-bearing names are refused; the narrow collector covers only those
name patterns.

The v3 `native_toolchain` A/B subject binds identity-only snapshots of exactly
seven executable files and requires matching observed version strings for all
seven selected tools plus one runtime `server_version_num` across both arms.
Adjacent `share`/`lib` trees, extensions, dynamic or system libraries, build
flags, source commits, and build provenance remain outside the closure, so it
cannot establish a source patch as the sole causal difference. `source_commit`
and `build_provenance` remain `unattested`; any performance decision is bounded
to the selected seven-file executable byte sets and the recorded runtime
environment.

Selecting a native-toolchain bindir also authorizes pre-reservation execution
of the seven selected local files with `--version`. Each direct command has a
30-second context deadline. The inspection provides no sandboxing, code
signing, provenance attestation, or complete containment of arbitrary
descendant processes, so only trusted local installations should be selected.

Ordinary pgbench series retain the exact `pgworkbench` executable and bind its
digest into `environment.json`; the producer and verifier reject byte drift.
Every native series also retains a canonical series-local copy of the seven
selected PostgreSQL executables. Native A/A verifies one shared run-level
protocol snapshot before creating each role's local copy; native-toolchain A/B
does the same with its role-specific snapshots. Paired verification later
requires both levels to remain intact. These are identity-only byte sets with
the limits described above. Docker rows instead retain the local Compose image
IDs reported in the linked transcript as population-segmentation fields; image
config/layer bytes are not part of the artifact closure. None of these
mechanisms proves source commit/build provenance, registry origin, publisher
identity, signatures, or absence of runtime mutation below the observed
boundaries.

`pgdrill` has a different boundary: it orchestrates recovery through an existing
backup provider and can make bounded recovery-assurance claims. The workbench
bridge can export unsigned, immutable identity provenance from a verified
ordinary experiment, but it refuses benchmark runs and does not create a
pgdrill configuration or report. Its optional predicate remains
human-reviewed input that a future isolated consumer must validate again; the
baseline itself is not backup, restore, PITR, RPO, RTO, or SLA evidence.
