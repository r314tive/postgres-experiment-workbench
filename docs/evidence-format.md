# Evidence Format

## Experiment run contracts

Current experiment-run producer contracts are:

- `pgworkbench.run-manifest/v1` in ordinary, utility, and benchmark
  `manifest.env` files that have no runner-owned six-port binding;
- `pgworkbench.run-manifest/v2` in operation-benchmark trial `manifest.env`
  files, with a required canonical runner-owned port-set digest;
- `pgworkbench.run-verdict/v1` in `verdict.env` and `verdict.json`;
- `pgworkbench.run-bundle-inventory/v1` in an extracted bundle's
  `.pgworkbench-bundle.json`;
- `pgworkbench.experiment-run-result/v1` from `experiment run --json`.

The CLI emits the experiment-result object only after the runner has initialized
that schema identity. Catalog, option, runtime, or pack validation that fails
before a run exists returns nonzero with a diagnostic on stderr and no result on
stdout; it never serializes a zero-value object as a versioned contract.

The manifest records a portable spec reference, exact spec digest, a digest of
effective execution parameters (including environment overrides), resolved
experiment identity, runtime backend, optional scenario-pack identity, metrics
mode, an observed runtime fingerprint, and portable artifact root. The logical
closed-field contract is mirrored by
[`schemas/run-manifest.schema.json`](../schemas/run-manifest.schema.json). Raw
hook parameters are omitted because they may contain private operator values;
digest reproducibility does not justify retaining them.

Operation benchmark trials use run-manifest v2 and carry a required canonical
`runtime_ports_digest`. It binds the runner-owned six-port snapshot retained in
the operation series to each linked run and to its experiment identity without
exposing unrelated ambient variables. Run-manifest v1 must omit the field
entirely; it may not serialize an empty placeholder. The operation verifier
requires the series-v2 typed snapshot, its digest, and every linked
run-manifest-v2 value to agree. It retains read compatibility for a legacy
operation-series-v1 plus run-manifest-v1 pair, with both new fields absent.

The Go runner reads the selected top-level experiment spec once and uses those
same bytes for parsing, catalog validation, planning, the result digest, and a
private read-only execution snapshot. The shell verifies the runner-owned
digest both before and after sourcing that snapshot and captures the snapshot,
not a later read of the logical scenario-pack path, as spec provenance. The
manifest keeps the logical portable spec reference and origin path; a concurrent
replacement of that path therefore cannot change the bytes executed by an
already-started run.

Utility-test runs have two specs with different roles. The generated adapter
under `.tmp/utility-tests/` is recorded by `experiment_spec_*`; the reviewable
source under `utility-tests/` is recorded by the complete
`source_spec_kind`, `source_spec_id`, `source_spec_ref`, and
`source_spec_digest` tuple. Ordinary experiments serialize those four source
fields as empty strings. The verifier accepts only the all-empty form or a
complete `utility-test` tuple, checks the portable source reference against the
source ID, requires the generated reference to remain under
`.tmp/utility-tests/`, and includes all four values in the experiment identity
digest. A derived utility run cannot also claim a scenario-pack identity. This
binds both the generated adapter bytes and source utility-test bytes into the
evidence without treating the ignored generated file as a versioned
scenario-pack asset; it does not independently replay or attest the semantic
transformation between those two files.

The runner first writes `runtime_fingerprint_status=unavailable`, starts the
disposable runtime, queries the named `runtime_fingerprint_target` for
`server_version_num`, derives the PostgreSQL major, and rewrites the manifest
with status `observed`. `primary` is the target for ordinary topologies;
`multi-version-upgrade` uses `upgrade-new`, the restore destination. The OS
and architecture are the producer binary's Go execution target (`GOOS` and
`GOARCH`), not a claim about every layer of a container image. A failed run may
remain `unavailable` when the server never became queryable; a passed run using
a versioned manifest must be `observed`.

The singular PostgreSQL version in the manifest describes only that named
target. In particular, it is not evidence of the source/target version pair in
a multi-version topology. The upgrade workload and assertions observe both
ends, while qualification of an exact `old->new` compatibility cell still
requires separate gate evidence for the pair.

The verdict binds to the exact bytes of `manifest.env`, repeats the experiment
identity, records terminal phase exits, and uses `run_dir=.`. An early failure
after manifest creation must still produce a failed verdict. Status is a closed
`passed|failed` enum: `passed` requires all three recorded exits to be zero,
while `failed` requires at least one nonzero exit. Both the writer and verifier
enforce this independently for env and JSON artifacts. Background workloads and
the metrics sampler contribute their real child exit status; before returning a
successful command, the runner also verifies the completed live artifact and
rewrites the terminal verdict to failed if that check does not pass.

When a spec declares a fixed `EXPERIMENT_METRICS_SAMPLES` count, the versioned
manifest records it and verification requires `metrics.csv` to contain exactly
that many data rows for a passed run. An empty value means duration-based
sampling and still requires at least one sample for a passed metrics-enabled
run. A terminal failed verdict may omit `metrics.csv` when setup ended before
the sampler could start; if the file exists it is still validated, and its
absence is never converted into a synthetic observation.

Ordinary experiment runs append four columns to the original 25-column
`metrics.csv` header: `database_oid`, `database_stats_reset`,
`wal_stats_reset` and `postmaster_started_at`. Each sample reads database
and WAL statistics in a single transaction with
`stats_fetch_consistency = 'snapshot'`. Timestamps use UTC; an empty reset
field means PostgreSQL returned NULL. Standalone `scripts/sample_metrics.sh`
uses the original header unless given `--with-context`. Appending requires
the same header. Both benchmark protocols retain their original format.

For ordinary runs, verification checks the CSV shape, numeric values and
sample order, including intermediate rows. A real reset is valid evidence,
but the [report](experiment-platform.md#report) suppresses affected deltas.
One sample is sufficient to observe a gauge, not a counter difference.

Bundle creation sorts files, normalizes tar/gzip metadata, hashes every source
file while copying, adds a complete content inventory, and returns an archive
digest. Verification after extraction checks schemas, cross-file bindings,
optional metrics semantics, and the complete inventory without relying on the
producer's old absolute path. Required manifest/verdict files, optional metrics,
and the bundle inventory must be regular files; symlinks are rejected before
their content is read.

Use `pgworkbench run verify --archive <file.tar.gz>` directly on a Workbench
archive. The CLI enforces [container limits](quickstart.md#4-inspect-the-result-and-export-evidence)
before accepting its contents. It does not execute programs from the archive.
Both archive and extracted-bundle verification require a complete inventory.

Use `pgworkbench run verify --bundle <extracted-run-dir>` for an extracted
bundle. In this mode `.pgworkbench-bundle.json` is mandatory, and every regular
file other than the inventory itself must have exactly one matching size and
SHA-256 entry. A missing inventory, a missing or changed inventoried artifact,
or an unlisted artifact fails verification. Plain `run verify` keeps the
inventory optional for an unbundled live run directory and cannot support a
complete extracted-bundle claim.
For utility-derived bundles the verifier also requires captured generated and
source spec bytes and compares both to their manifest digests. Declared utility
outputs must each exist as a non-empty regular file below `artifacts/utility/`
and are covered by the same inventory.

The schemas under `schemas/` describe JSON artifacts. The env manifest/verdict
use the same closed field set enforced directly by `pgworkbench run verify`.
Legacy unversioned runs remain readable. Current producers select v1 when the
v2-only runtime-port binding is absent and v2 when it is present. v0.2.7 reads
both versions; readers predating v0.2.7 reject v2.

Runtime fingerprint verification checks the canonical fields, derives the major
again from `server_version_num`, includes the values in experiment identity,
and binds the final manifest to the verdict. It does not attest the producer
host, authenticate the PostgreSQL server, or turn one observed tuple into a
compatibility or support claim.

## Benchmark contracts

The implemented benchmark JSON-schema contracts are listed below. Some are
complete files and some are typed subdocuments embedded in another artifact;
the table makes that storage boundary explicit.

| Contract | Schema | Producer location |
| --- | --- | --- |
| `pgworkbench.benchmark-protocol/v1` | [`benchmark-plan.schema.json`](../schemas/benchmark-plan.schema.json) | `plan.json`; its version field is `protocol_schema_version` |
| `pgworkbench.benchmark-protocol/v2` | [`benchmark-plan.schema.json`](../schemas/benchmark-plan.schema.json) | explicitly opted-in `plan.json`; never inferred from a v1 spec |
| `pgworkbench.benchmark-cache-state/v1` | [`benchmark-cache-state.schema.json`](../schemas/benchmark-cache-state.schema.json) | linked trial `artifacts/benchmark/controls/cache-state.json`, re-derived from sibling `cache-state.tsv` |
| `pgworkbench.benchmark-statistics-reset/v1` | [`benchmark-statistics-reset.schema.json`](../schemas/benchmark-statistics-reset.schema.json) | linked trial `artifacts/benchmark/controls/statistics-reset.json`, re-derived from sibling `statistics-reset.tsv` |
| `pgworkbench.benchmark-collector-overhead/v1` | [`benchmark-collector-overhead.schema.json`](../schemas/benchmark-collector-overhead.schema.json) | linked trial `artifacts/benchmark/controls/collector-overhead.json`, re-derived from sibling `collector-overhead.tsv` |
| `pgworkbench.benchmark-resource-budget/v1` | [`benchmark-resource-budget.schema.json`](../schemas/benchmark-resource-budget.schema.json) | linked trial `artifacts/benchmark/controls/resource-budget.json`, re-derived from sibling `resource-budget-source.json` |
| `pgworkbench.pgbench-result/v1` | [`benchmark-pgbench-result.schema.json`](../schemas/benchmark-pgbench-result.schema.json) | `trials/NNN.json` under `pgbench`; parsed from the linked run's final summary |
| `pgworkbench.pgbench-log-result/v1` | [`benchmark-pgbench-log-result.schema.json`](../schemas/benchmark-pgbench-log-result.schema.json) | `trials/NNN.json` under `transaction_log`; parsed from all linked plain worker logs |
| `pgworkbench.benchmark-postgres-metrics/v2` | [`benchmark-postgres-metrics.schema.json`](../schemas/benchmark-postgres-metrics.schema.json) | mandatory `trials/NNN.json` subdocument for a passed trial; independently derived from linked `metrics.csv`, the declared collector interval, and protocol-v2 reset/timing controls over the measure window |
| `pgworkbench.benchmark-phase-timeline/v3` | [`benchmark-phase-timeline.schema.json`](../schemas/benchmark-phase-timeline.schema.json) | mandatory in new `trials/NNN.json`; normalized from the linked run's eleven-row `artifacts/benchmark/phases.tsv`, whose run/trial-bound rows must byte-match `driver-logs/trial-NNN-phases.tsv`; the parser retains read/verify compatibility for legacy v1/v2 timelines |
| `pgworkbench.benchmark-effective-settings/v1` | [`benchmark-effective-settings.schema.json`](../schemas/benchmark-effective-settings.schema.json) | paired A/A and A/B `trials/NNN.json` subdocument; independently re-derived from the linked run's narrow `artifacts/benchmark/effective-pg-settings.tsv` inside the prepare phase |
| `pgworkbench.benchmark-trial/v1` | [`benchmark-trial.schema.json`](../schemas/benchmark-trial.schema.json) | `trials/NNN.json` |
| `pgworkbench.benchmark-environment/v1` | [`benchmark-environment.schema.json`](../schemas/benchmark-environment.schema.json) | `environment.json` after at least one valid trial establishes the series environment |
| `pgworkbench.benchmark-scenario-pack/v1` | [`benchmark-scenario-pack.schema.json`](../schemas/benchmark-scenario-pack.schema.json) | pack-bound series `protocol/scenario-pack.json`; portable full file inventory whose exact bytes and independently recomputed pack digest are bound from `result.json` |
| `pgworkbench.native-toolchain/v1` | [`native-toolchain.schema.json`](../schemas/native-toolchain.schema.json) | native ordinary-benchmark and operation series `protocol/native-toolchain/manifest.json`, A/A `toolchain/manifest.json`, and A/B v3–v4 `toolchains/<role>/manifest.json`; each linked ordinary series also keeps its canonical series-local snapshot. Every manifest binds an identity-only snapshot of seven native PostgreSQL executables and their observed versions; adjacent installation/system dependencies and source/build provenance remain unattested |
| `pgworkbench.benchmark-series/v1` | [`benchmark-series.schema.json`](../schemas/benchmark-series.schema.json) | `result.json` |
| `pgworkbench.benchmark-series/v2` | [`benchmark-series.schema.json`](../schemas/benchmark-series.schema.json) | PgBouncer-target `result.json`; requires the runner-owned published PgBouncer port, while direct-PostgreSQL producers remain exact v1 and omit the inactive field |
| `pgworkbench.benchmark-comparison/v1` | [`benchmark-comparison.schema.json`](../schemas/benchmark-comparison.schema.json) | `benchmark compare --json` output; not persisted automatically |
| `pgworkbench.benchmark-bundle/v1` | [`benchmark-bundle-inventory.schema.json`](../schemas/benchmark-bundle-inventory.schema.json) | `benchmark-bundle.json` at the extracted bundle root |
| `pgworkbench.benchmark-host-qualification/v1` | [`benchmark-host-qualification.schema.json`](../schemas/benchmark-host-qualification.schema.json) | standalone `benchmark host-inspect --output` artifact; unsigned and operator-recorded |
| `pgworkbench.benchmark-aa-protocol/v1` | [`benchmark-aa-protocol.schema.json`](../schemas/benchmark-aa-protocol.schema.json) | `runs/benchmark-aa/<id>/protocol.json`; binds one unchanged subject, two replication roles, the fixed `AB,BA,...` schedule, strict qualification, and decision-free diagnostics |
| `pgworkbench.benchmark-aa-run/v1` | [`benchmark-aa-run.schema.json`](../schemas/benchmark-aa-run.schema.json) | `runs/benchmark-aa/<id>/result.json`; embeds reconstructed blocks, bookend/settings assessments, diagnostic results, and the permanent `diagnostic-only` conclusion |
| `pgworkbench.benchmark-aa-source-closure/v1` | nested in [`benchmark-aa-run.schema.json`](../schemas/benchmark-aa-run.schema.json) | required compact A/A result commitment binding root/file/directory counts, total bytes, and a streamed canonical tree digest over both arm series plus every distinct linked run; the detailed list remains in the bundle inventory, and live private modes normalize to portable bundle modes |
| `pgworkbench.benchmark-aa-bundle/v1` | [`benchmark-aa-bundle-inventory.schema.json`](../schemas/benchmark-aa-bundle-inventory.schema.json) | `benchmark-aa-bundle.json` at the extracted A/A bundle root |
| `pgworkbench.benchmark-noise-profile/v1` | [`benchmark-noise-profile.schema.json`](../schemas/benchmark-noise-profile.schema.json) | `runs/benchmark-design/<id>/noise-profile.json`; derived only from a completed independently verified A/A closure and remains calibration-only |
| `pgworkbench.benchmark-design/v1` | [`benchmark-design.schema.json`](../schemas/benchmark-design.schema.json) | existing `runs/benchmark-design/<id>/design.json`; byte-preserving read/verify support, marked legacy planning-only and ineligible as a current-method design |
| `pgworkbench.benchmark-design/v2` | [`benchmark-design-v2.schema.json`](../schemas/benchmark-design-v2.schema.json) | historical study v1 input; explicit independent-normal model, calibration sigma upper bound, finite-sample power enumeration and Student-t interval for the same unit-center mean |
| `pgworkbench.benchmark-noise-profile/v2` | [`benchmark-noise-profile-v2.schema.json`](../schemas/benchmark-noise-profile-v2.schema.json) | A/A raw quartets and directed log-point noise; v1 remains readable for older designs |
| `pgworkbench.benchmark-design/v3` | [`benchmark-design-v3.schema.json`](../schemas/benchmark-design-v3.schema.json) | current fixed sample size and conditional power for the mean directed log contrast |
| `pgworkbench.benchmark-design-bundle/v1` | [`benchmark-design-bundle-inventory.schema.json`](../schemas/benchmark-design-bundle-inventory.schema.json) | `benchmark-design-bundle.json` at the extracted design bundle root; inventories the design plus the complete transitive A/A closure |
| `pgworkbench.benchmark-study-preview/v1` | [`benchmark-study-preview.schema.json`](../schemas/benchmark-study-preview.schema.json) | offline design applicability and balanced seeded schedule preview; no execution or host qualification |
| `pgworkbench.benchmark-study-protocol/v1` | [`benchmark-study-protocol.schema.json`](../schemas/benchmark-study-protocol.schema.json) | immutable study protocol binding verified design, specifications, schedule and execution policy |
| `pgworkbench.benchmark-study-execution/v1` | [`benchmark-study-execution.schema.json`](../schemas/benchmark-study-execution.schema.json) | exact scheduled attempt journal; missing or invalid outcomes cannot produce a completed study decision |
| `pgworkbench.benchmark-study-run/v1` | [`benchmark-study-run.schema.json`](../schemas/benchmark-study-run.schema.json) | independently rederived study result with complete source inventory and model-conditional mean/Student-t analysis |
| `pgworkbench.benchmark-study-protocol/v2` | [`benchmark-study-protocol-v2.schema.json`](../schemas/benchmark-study-protocol-v2.schema.json) | binds design v3, schedule and log-ratio analysis to new outcomes |
| `pgworkbench.benchmark-study-run/v2` | [`benchmark-study-run-v2.schema.json`](../schemas/benchmark-study-run-v2.schema.json) | log-point model and back-transformed effect and interval in ordinary percent |
| `pgworkbench.benchmark-study-bundle/v1` | [`benchmark-study-bundle.schema.json`](../schemas/benchmark-study-bundle.schema.json) | closed `benchmark-study-bundle.json` at the extracted outer root; includes the complete self-contained study, design/calibration and fresh trial evidence |
| `pgworkbench.benchmark-ab-protocol/v3` | [`benchmark-ab-protocol.schema.json`](../schemas/benchmark-ab-protocol.schema.json) | `runs/benchmark-ab/<id>/protocol.json`; binds `pg_config` or the bounded native executable-byte-set subject plus the assigned-GUC parser/source contract |
| `pgworkbench.benchmark-ab-run/v3` | [`benchmark-ab-run.schema.json`](../schemas/benchmark-ab-run.schema.json) | `runs/benchmark-ab/<id>/result.json`; includes independently derived per-arm effective-settings assessment |
| `pgworkbench.benchmark-ab-protocol/v4` | [`benchmark-ab-protocol-v4.schema.json`](../schemas/benchmark-ab-protocol-v4.schema.json) | fixes the median of complete AB/BA log contrasts and bootstrap settings; [scheduler 4.1.0 fixes rounding, 4.0.0 remains readable](benchmark-ab.md#rounding-and-historical-reports) |
| `pgworkbench.benchmark-ab-run/v4` | [`benchmark-ab-run-v4.schema.json`](../schemas/benchmark-ab-run-v4.schema.json) | records unit log ratios, signed percent effect and interval, including exact zeros |
| `pgworkbench.benchmark-ab-bundle/v1` | [`benchmark-ab-bundle-inventory.schema.json`](../schemas/benchmark-ab-bundle-inventory.schema.json) | `benchmark-ab-bundle.json` at the extracted A/B bundle root |
| `pgworkbench.benchmark-history/v1` | [`benchmark-history.schema.json`](../schemas/benchmark-history.schema.json) | `runs/benchmark-history/<id>/result.json`; compatible series over time in one canonical environment-population digest, normalizing only the native snapshot's run-specific location, always descriptive |
| `pgworkbench.benchmark-history-bundle/v1` | [`benchmark-history-bundle-inventory.schema.json`](../schemas/benchmark-history-bundle-inventory.schema.json) | `benchmark-history-bundle.json` at the extracted history bundle root |
| `pgworkbench.benchmark-campaign-protocol/v1` | [`benchmark-campaign-protocol.schema.json`](../schemas/benchmark-campaign-protocol.schema.json) | `runs/benchmark-campaign/<id>/protocol.json`; predeclared ordered independent series |
| `pgworkbench.benchmark-campaign-execution/v1` | [`benchmark-campaign-execution.schema.json`](../schemas/benchmark-campaign-execution.schema.json) | `runs/benchmark-campaign/<id>/executions/NNN.json` |
| `pgworkbench.benchmark-campaign-run/v1` | [`benchmark-campaign-run.schema.json`](../schemas/benchmark-campaign-run.schema.json) | `runs/benchmark-campaign/<id>/result.json`; always descriptive with no aggregate decision |
| `pgworkbench.benchmark-campaign-bundle/v1` | [`benchmark-campaign-bundle-inventory.schema.json`](../schemas/benchmark-campaign-bundle-inventory.schema.json) | `benchmark-campaign-bundle.json` at the extracted campaign bundle root |
| `pgworkbench.operation-benchmark-spec/v1` | [`operation-benchmark-spec.schema.json`](../schemas/operation-benchmark-spec.schema.json) | strict source `benchmarks/operations/**/*.json`, retained as an immutable series snapshot |
| `pgworkbench.operation-result/v1` | [`operation-result.schema.json`](../schemas/operation-result.schema.json) | exact standardized linked-run result for `operation-result` measurement bases; never interpreted as TPS |
| `pgworkbench.operation-benchmark-series/v1` | [`operation-benchmark-series.schema.json`](../schemas/operation-benchmark-series.schema.json) | descriptive `runs/operation-benchmarks/<id>/result.json`; binds the clean execution contract, bounded recomputable input closure, retained engine bytes, and native seven-file toolchain identity when applicable |
| `pgworkbench.operation-benchmark-series/v2` | [`operation-benchmark-series.schema.json`](../schemas/operation-benchmark-series.schema.json) | current descriptive operation-series `result.json`; additionally requires the typed distinct six-port snapshot and canonical digest linked to every run-manifest-v2 trial |
| `pgworkbench.operation-benchmark-bundle/v1` | [`operation-benchmark-bundle-inventory.schema.json`](../schemas/operation-benchmark-bundle-inventory.schema.json) | unsigned `operation-benchmark-bundle.json` at the extracted bundle root; its canonical `series_ref` is required to resolve to the exact series being verified |
| `pgworkbench.benchmark-import/v1` contract `1.1.0` | [`benchmark-import.schema.json`](../schemas/benchmark-import.schema.json) | descriptive offline import `result.json`; strict pinned parsers record driver commit and error/timing completeness without becoming series or decision input |
| `pgworkbench.benchmark-import-mapping/v1` | [`benchmark-import-mapping.schema.json`](../schemas/benchmark-import-mapping.schema.json) | retained `raw/mapping.json` only for generic legacy HammerDB/BenchBase typed JSON Pointer selection; pinned strict formats need no mapping |
| `pgworkbench.benchmark-driver-execution/v2` contract `2.0.0` | [`benchmark-driver-execution.schema.json`](../schemas/benchmark-driver-execution.schema.json) | immutable descriptive native BenchBase/HammerDB/sysbench single-trial envelope; binds fixed argv, loopback/non-system target policy plus explicit operator acknowledgement, adapter-selected staged runtime closure, retained lock/input/output bytes, and nested strict import without ownership, complete host-runtime, source-to-binary, or decision claims |
| `pgworkbench.benchmark-driver-execution-inventory/v2` | [`benchmark-driver-execution-inventory.schema.json`](../schemas/benchmark-driver-execution-inventory.schema.json) | closed exact file set for a relocatable external-driver execution directory, including every retained runtime-closure file |
| `pgworkbench.sysbench-native-run-config/v1` | [`benchmark-driver-sysbench-config.schema.json`](../schemas/benchmark-driver-sysbench-config.schema.json) | closed non-secret sysbench PostgreSQL target and workload-control input used to reconstruct fixed argv |
| `pgworkbench.hammerdb-v6-native-run-config/v1` | [`benchmark-driver-hammerdb-config.schema.json`](../schemas/benchmark-driver-hammerdb-config.schema.json) | closed non-secret HammerDB v6.0 PostgreSQL TPROC-C/TPROC-H execute-only input used to reconstruct adapter-generated Tcl |
| `pgworkbench.benchmark-import-bundle/v1` | [`benchmark-import-bundle-inventory.schema.json`](../schemas/benchmark-import-bundle-inventory.schema.json) | `benchmark-import-bundle.json` at the extracted import bundle root |
| `pgworkbench.release-evidence-bundle/v1` | [`release-evidence-bundle-inventory.schema.json`](../schemas/release-evidence-bundle-inventory.schema.json) | generated `release-evidence-bundle.json` at the extracted flat release-evidence chain root; unsigned internal-consistency inventory, not remote evidence authentication or release authorization |
| `pgworkbench.release-remote-object/v1` | [`release-remote-object.schema.json`](../schemas/release-remote-object.schema.json) | single-file unsigned HTTPS observation retaining exact index and typed gate record bytes; offline verification replays digests and semantics, never producer identity, retention or release authorization |

External-driver execution v2 adds
`execution.json.inputs.driver_runtime`. It records the adapter strategy,
canonical `inputs/runtime` root, retained entrypoint, sorted file references
with normalized modes, file count, total bytes, and a SHA-256 digest of the
canonical runtime-file list. The execution inventory separately closes the
whole artifact directory. Verification scans both: an unlisted artifact file,
a missing or extra runtime file, mode drift, a changed byte, or a runtime tree
that cannot be independently reconstructed for the pinned adapter fails.
The invocation records `adapter-owned-staged-driver-runtime-v2`,
`staged-copy-with-pre-post-tree-match`, and `minimal-fixed-v2`; a verifier does
not accept the legacy invocation policy under this schema.

The three runtime strategies close different file sets. BenchBase
uses `jar-manifest-transitive-closure/v1`, follows the entry JAR's transitive
manifest `Class-Path`, and adds `config/plugin.xml`; HammerDB uses
`hammerdb-self-contained-launcher/v1` and requires exactly the staged `hammerdbcli`
file; sysbench uses `sysbench-pinned-lua-closure/v1` and requires the staged
executable, selected workload Lua file, and `oltp_common.lua`, with a fixed
staged `LUA_PATH`. The corresponding entrypoints are
`inputs/runtime/benchbase.jar`, `inputs/runtime/hammerdbcli`, and
`inputs/runtime/bin/sysbench`. These controls justify only
`driver_runtime_closure_attested=true`. The same artifact requires
`source_to_binary_attested=false` and
`host_runtime_dependencies_attested=false`: the registry source relation, JRE,
dynamic libraries, kernel, and database preparation are not proven by the
runtime tree.

Series verification parses the immutable `benchmark-spec.env` snapshot and
checks the normalized target/endpoint contract, target-topology source,
cache/reset/collector, placement, resource-budget, and random-seed declarations
against `plan.json`. Replacing a valid plan value and
recomputing its identity digests therefore does not detach it from its source
spec snapshot.

The final summary and transaction-log normalizations cover different evidence.
The former records pgbench's run-level totals and means; the latter derives
per-transaction latency distributions and counter evidence. The raw files stay
unchanged in the linked experiment run and are referenced from each trial by
portable path, size, and SHA-256 digest. For ordinary closed-loop output,
pgbench's summary mean is derived from its global client-time window rather
than the plain log's transaction-interval accumulator; verification retains
both. The summary is bound to an interval re-derived from TPS, clients,
transaction counts, and the original printed precisions. A full raw-log mean
may not exceed that interval's upper bound. No empirical lower-gap percentage
is recorded because pgbench provides no universal bound for time outside its
per-transaction intervals. Typed execution fixes progress output off, so the
detailed-summary marker is itself protocol-bound: it is present exactly for a
declared rate or latency limit, not accepted as a summary-controlled switch.

The PostgreSQL sampler normalization selects the minimal sample sequence that
brackets the measure phase. It records exact CSV identity and coverage, the
declared interval, the observed maximum consecutive gap, an explicit maximum
gap of two declared intervals, lossless decimal deltas for
`pg_stat_database`/`pg_stat_wal` cumulative counters, and mean/max values for
session/lock gauges. Protocol v2 additionally binds the typed collector/reset
artifacts and their raw sources. Calibrated timing rows must correlate one for
one with regular `metrics.csv` rows; at most one untimed terminal boundary row
is allowed.

Before any measured workload starts, the experiment runner waits for an empty,
non-symlink `.metrics-ready` directory token. Under benchmark contract v2, the
Go-owned sampler publishes it only after parsing a quote-aware, typed 25-field
SQL row and writing the first complete row to regular `metrics.csv`; successful
publication verifies exact mode `0700`. The compatibility sampler publishes the
same token with one `mkdir` under umask `077`, but only claims that its first
`psql` invocation completed and appended a row; it does not inherit the v2 typed
CSV claim. The runner consumes the token with `rmdir`, so a raced file, FIFO,
symlink, or nonempty directory fails without opening attacker-controlled state.
Exiting or timing out before that boundary fails the run. Duration collectors
handle the runner's cooperative stop request, publish the final boundary row,
and must exit zero; an unhandled status 143 is never normalized to success.

Samplers and declared background workloads stay inside the Go experiment
runner's single process group. A fresh Bash supervisor retains each direct
command as an unreaped job and accepts only an atomically created fixed-path
directory token, so shell cleanup never signals a cached PID, blocks opening a
raced FIFO, or creates a detached watchdog. The job
signal is leader-scoped; the Go runner is the final containment gate for every
descendant in the shared group. If the shell exits while any residual process
is alive, the Go runner applies bounded whole-group TERM/KILL cleanup, fails the
command, and atomically replaces any transient passed shell verdict with a
failed terminal artifact. After SIGKILL it spends at most one additional second
polling for process-group disappearance. Containment is reported as confirmed
only after an error-free cleanup sequence and successful absence probe; a
still-visible group or any TERM, KILL, or status-probe error remains in the
command error, and an unconfirmed terminal verdict says so explicitly. SIGHUP,
SIGINT, and SIGTERM received by the Go runner follow the same cleanup and
verdict path; they remain distinct from an execution timeout
(`timed_out=false`) and use conventional exit codes 129, 130, or 143 for the
received signal. The result's
`termination_signal` names the last cleanup signal attempted by the runner, not
the received signal and not proof of successful containment. When that field is
present, the machine-readable result also requires `containment_status` with
`confirmed` or `unconfirmed`; the field is omitted when no cleanup signal was
attempted, and any result carrying cleanup metadata has `status=failed`. Public
direct `run` and shorthand shell execution always
delegate through that Go boundary, regardless of ambient
`PGWORKBENCH_SUPERVISED`; only the runner's private argv action can enter the
supervised shell body.

A cumulative counter decrease is invalid unless the matching satisfied
runner-managed reset timestamp lies between exactly those two selected
samples. Across that proven boundary, normalization sums the observed
pre-reset increments and the current post-reset cumulative value and marks a
two-segment delta. This is an observed lower bound: work between the last
pre-reset sample and the reset itself is not recoverable. A second or
wrong-scope decrease, a cadence gap over the explicit bound, changed database,
malformed/non-monotonic timestamp, missing boundary sample, or unsupported
PostgreSQL 15-19 major makes the trial invalid. Verification reopens
`metrics.csv` plus both control JSON/raw pairs and re-derives the complete
subdocument; the deltas remain descriptive observations, not tuning or causal
conclusions.

### CLI lifecycle

```bash
# Resolve the versioned protocol without executing it.
pgworkbench benchmark plan --json pgbench/smoke

# Produce a series and its linked experiment runs.
pgworkbench benchmark run \
  --runtime docker --run-id example-series --subject baseline pgbench/smoke

# Read and then independently verify the live series artifact.
pgworkbench benchmark run-show --json example-series
pgworkbench benchmark run-verify --json example-series

# Verification is a precondition of bundle creation.
pgworkbench benchmark run-bundle --json \
  example-series generated/example-series.tar.gz

# After extraction, point --bundle at the series directory inside the archive.
pgworkbench benchmark run-verify --json --bundle \
  <extracted-root>/runs/benchmarks/example-series

# Verify/compare two distinct series and emit, but do not auto-save, a result.
pgworkbench benchmark compare --json <baseline-series> <candidate-series>

# Record and independently verify a bounded operator-recorded host snapshot.
pgworkbench benchmark host-inspect --output host-qualification.json \
  --storage-path /path/to/postgres-data --storage-label postgres-data \
  --client-placement same-host
pgworkbench benchmark host-verify --json host-qualification.json

# Execute one unchanged subject through two fresh roles in a fixed AB,BA
# schedule. The complete strict options are listed in benchmark-aa.md.
pgworkbench benchmark aa-run [options] <benchmark>
pgworkbench benchmark aa-show --json <aa-run-id>
pgworkbench benchmark aa-verify --json <aa-run-id>
pgworkbench benchmark aa-bundle \
  <aa-run-id> generated/benchmark-aa.tar.gz
pgworkbench benchmark aa-verify --json --bundle \
  <extracted-root>/runs/benchmark-aa/<aa-run-id>

# Execute two fresh series in a predeclared AB/BA schedule. The complete strict
# qualification and analysis options are listed in benchmark-ab.md.
pgworkbench benchmark ab-run [options] \
  <baseline-benchmark> <candidate-benchmark>
pgworkbench benchmark ab-show --json <ab-run-id>
pgworkbench benchmark ab-verify --json <ab-run-id>
pgworkbench benchmark ab-bundle \
  <ab-run-id> generated/benchmark-ab.tar.gz
pgworkbench benchmark ab-verify --json --bundle \
  <extracted-root>/runs/benchmark-ab/<ab-run-id>

# Compatible series over time remain a descriptive history.
pgworkbench benchmark history-create --history-id nightly \
  <series-a> <series-b>
pgworkbench benchmark history-verify nightly
pgworkbench benchmark history-bundle nightly generated/nightly.tar.gz

# Heterogeneous specs may share a predeclared descriptive campaign.
pgworkbench benchmark campaign-run --campaign-id saturation \
  pgbench/saturation/c01 pgbench/saturation/c04
pgworkbench benchmark campaign-verify saturation
pgworkbench benchmark campaign-bundle saturation generated/saturation.tar.gz

# A descriptive external-driver import has its own relocated inventory gate.
pgworkbench benchmark import-bundle <import> generated/import.tar.gz
pgworkbench benchmark import-verify --bundle \
  <extracted-root>/imports/<artifact-digest>

# A native external-driver execution includes its closed staged runtime closure
# and is already a closed relocatable directory.
pgworkbench benchmark driver-run-verify <driver-execution>/execution.json
```

`benchmark run` internally verifies every successful linked experiment before
accepting its normalized trial. It does not replace the series-level
`benchmark run-verify` command. Plain verification checks a live series and its
linked runs but does not require a bundle inventory. Bundle verification
requires the inventory and rejects missing, changed, duplicate, or unlisted
regular files across the complete extracted tree.

Current comparison output is also bounded evidence. Every producer-generated
environment has `qualification=unqualified-local`; smoke series use evidence
class `unqualified-local-smoke` and measurement series use
`unqualified-local-measurement`. More fundamentally, independent series are not
a counterbalanced schedule. Therefore ordinary comparison artifacts may report
invalid, not-comparable, or inconclusive input, but can never issue an improved,
regressed, equivalence, or no-regression performance verdict, even if an
operator edits a qualification label.

### Live artifact tree

A completed live series has this shape. Parenthesized entries are conditional;
a failed execution may stop before every planned trial is produced.

```text
runs/benchmarks/<series-id>/
├── benchmark-spec.env
├── plan.json
├── protocol/
│   ├── scenario-pack.json             (full portable inventory when pack-bound)
│   ├── experiment-spec.env
│   ├── workload-spec.env
│   ├── postgresql.conf
│   ├── target-topology.env
│   └── workload-script.sql          (custom workload only)
├── environment.json                 (after a valid trial)
├── result.json
├── runs.tsv
├── summary.md
├── trials/
│   ├── 001.json
│   └── ...
└── driver-logs/
    ├── trial-001.log
    ├── trial-001-phases.tsv
    └── ...

runs/<series-id>-t001/
├── manifest.env
├── verdict.env
├── verdict.json
├── driver/
│   ├── pgbench-summary.log
│   └── pgbench-raw/
│       └── <plain worker logs>
├── artifacts/benchmark/
│   ├── phases.tsv                     (primary run/trial-bound journal)
│   ├── effective-pg-settings.tsv      (paired A/A and A/B trials only)
│   └── controls/                      (protocol v2 only)
│       ├── cache-state.{json,tsv}
│       ├── statistics-reset.{json,tsv}
│       ├── collector-overhead.{json,tsv}
│       ├── resource-budget.json
│       └── resource-budget-source.json
├── metrics.csv                       (when enabled)
├── snapshots/                        (when enabled)
└── <other normal experiment evidence>
```

`plan.json` uses portable scenario-pack references, and the protocol inputs are
copied below the series directory; neither requires the producer's old absolute
source paths. `result.json` is the authoritative series document. `runs.tsv`
and `summary.md` are human-oriented indexes, while each trial JSON binds the
linked experiment run, final summary, raw transaction logs, normalization
result, normalized phase timeline, validity status/reasons, primary metric, and
the bounded environment digest when that trial established one. Paired A/A and
A/B trials also bind a normalized `effective_settings` record to the exact raw
TSV, paired-protocol digest, trial identity, server version, and prepare-phase
journal.

When scenario-pack identity is configured, `result.json.scenario_pack` binds the
pack id/version/content digest, the canonical inventory reference, and the exact
inventory-file digest. Verification strictly reparses the retained manifest and
sorted file list and independently recomputes the pack digest. Producer-side
full-pack checks occur immediately before and after each trial and before series
finalization. Because execution still uses the live pack root, a transient
change-and-revert wholly inside a trial remains outside this evidence claim.

### Bundle tree

Bundle creation first verifies the live series, copies the complete series tree
and every distinct linked experiment run, inventories the copied regular files,
and creates a deterministic archive. After extraction its layout is:

```text
pgworkbench-benchmark-<series-id>/
├── benchmark-bundle.json
└── runs/
    ├── benchmarks/<series-id>/...
    ├── <series-id>-t001/...
    └── ...
```

The inventory identifies the series and binds every other regular file by
portable path, size, and SHA-256 digest. Symlinks and non-regular source files
are rejected. Relocated verification infers the artifact root from the supplied
series directory and never relies on the producer's old absolute path.

### Bounded environment fingerprint

`environment.json` binds the runtime kind, producer `GOOS`/`GOARCH`, driver and
parser versions, observed PostgreSQL server version/major, PostgreSQL
configuration identity, engine version/commit and retained executable digest,
scenario-pack identity, and the fixed `unqualified-local` qualification into a
digest shared by every valid trial in the series. Docker rows also include the
local driver/target image IDs reported by Compose; native rows bind the seven-file
PostgreSQL toolchain snapshot. Environment drift inside one series makes the
affected trial invalid.

`environment.json` is a bounded runtime fingerprint. Its closure excludes
hardware topology, kernel policy, image publisher/signature and repository
digest, firmware, storage path, declared client placement, clocks, thermal
state, and background interference. `plan.json` identity-binds the
cache/reset/collector, client-placement, and resource-budget declarations
without attesting or enforcing them. A separate unsigned, operator-recorded
host-qualification artifact covers a selected subset of those observations;
verification checks its internal content, not host identity, dedicated
ownership, current state, or collection provenance.

The v1 PostgreSQL sampler identity and interval are bound, and its
measurement-window coverage is verified. Metrics v2 also records and enforces
the explicit two-interval wall-clock cadence bound. An ordinary series does not
independently prove v1 declarations for cache state, operator-managed resets,
overhead calibration, or resource budgets. Explicit protocol v2 requires the
four run/trial/protocol-bound control artifacts above instead. Each is strictly
parsed, bound to a phase window, checked against its raw digest and size, and
independently re-derived. Calibrated overhead rows must follow the exact nominal
interval; metrics normalization permits only one separately identified untimed
terminal boundary sample. These checks remain unsigned local evidence, and the
cache artifact covers PostgreSQL shared-buffer residency rather than the OS
page cache.

### Counterbalanced A/A closure

An A/A run lives under `runs/benchmark-aa/<id>/` and references two fresh
ordinary series under `runs/benchmarks/<id>-a/` and
`runs/benchmarks/<id>-b/`. The verifier reopens both series and their linked
runs, reconstructs the fixed `AB,BA,...` blocks, re-parses every narrow
effective `pg_settings` source, checks cross-arm equality, verifies the strict
qualification bookends, and recomputes dispersion, confidence-interval width,
order contrast, time trend, missingness, and terminal status. It cannot derive
a threshold, winner, A/B verdict, or `GO`; `conclusion` stays
`diagnostic-only`.

`aa-bundle` captures the A/A directory, both series, and every distinct linked
experiment run. The inventory binds sorted portable file and directory paths,
exact file sizes and SHA-256 digests, normalized modes, explicit file and
directory counts, both series result digests, the A/A result digest, and a
canonical tree digest over both entry sets. Empty directories are retained.

```text
pgworkbench-benchmark-aa-<id>/
├── benchmark-aa-bundle.json
└── runs/
    ├── benchmark-aa/<id>/...
    ├── benchmarks/<id>-a/...
    ├── benchmarks/<id>-b/...
    └── <all distinct linked experiment runs>/...
```

Bundle files are `0644` and directories are `0755`. Preserve those modes when
extracting under a restrictive umask, then verify from the relocated path:

```bash
mkdir relocated-aa
tar -xpzf generated/benchmark-aa.tar.gz -C relocated-aa
pgworkbench benchmark aa-verify --json --bundle \
  relocated-aa/pgworkbench-benchmark-aa-<id>/runs/benchmark-aa/<id>
```

Required-inventory verification rejects missing, changed, duplicate, unlisted,
mode-drifted, symlinked, hard-linked, or non-regular files, and extra or missing
directories. The complete contract is in [benchmark-aa.md](benchmark-aa.md).

### Immutable design closure

`design-create` is offline. It accepts only a completed, independently verified
A/A closure, derives one `pgworkbench.benchmark-noise-profile/v2`, and writes it
beside one `pgworkbench.benchmark-design/v3` under
`runs/benchmark-design/<id>/`. The profile treats a
complete AB/BA pair as one independent unit. The design fixes its effect and
practical-boundary inputs, conditional confidence and power targets,
randomization seed, derived unit count, exclusion policy, and no-extension
stopping rule before a later study runs. V3 uses log-point sample SD and a one-sided sigma
bound to plan a Student-t interval of the mean of these same unit centers;
the independent-normal/common-variance assumptions require explicit operator
acknowledgement. V1 and v2 are verified with their original semantics and
digests. Only v3 is eligible for new studies. A/B v4 estimates a median
instead and does not consume any design.

The design bundle contains that directory plus the source A/A run, both source
series, and every distinct linked experiment run. Its inventory binds the
design, profile, A/A, and series identities and the exact normalized file and
directory closure:

```text
pgworkbench-benchmark-design-<id>/
├── benchmark-design-bundle.json
└── runs/
    ├── benchmark-design/<id>/...
    ├── benchmark-aa/<aa-id>/...
    ├── benchmarks/<aa-id>-a/...
    ├── benchmarks/<aa-id>-b/...
    └── <all distinct linked A/A experiment runs>/...
```

Relocated verification first checks the outer inventory, then reopens the
entire A/A closure and independently recalculates the noise profile and sample
size. It does not execute a benchmark or promote calibration into an outcome.
See [benchmark-design.md](benchmark-design.md) for the estimator, CLI, and
assurance boundary.

### Counterbalanced A/B closure

The candidate implements the A/B producer and independent live/bundle verifier.
Its orchestration directory is `runs/benchmark-ab/<id>/`, while the
baseline and candidate stay as ordinary immutable series under
`runs/benchmarks/<id>-a/` and `runs/benchmarks/<id>-b/`. `result.json` uses
artifact-root-relative references for both series and A/B-run-relative file
references for the protocol and before/after qualification records. The
verifier reopens both complete series and bookends, reconstructs every block,
reruns the recorded paired analysis (v3 pooled block percentages or v4 unit log ratios), re-parses every narrow effective `pg_settings` source,
requires within-arm stability and a real cross-arm value/unit difference, and
re-derives the terminal decision. `ab-bundle`
captures that complete closure plus every linked experiment run in a sorted
digest/size inventory; `ab-verify --bundle` requires and checks that inventory
after relocation.

```text
pgworkbench-benchmark-ab-<id>/
├── benchmark-ab-bundle.json
└── runs/
    ├── benchmark-ab/<id>/...
    ├── benchmarks/<id>-a/...
    ├── benchmarks/<id>-b/...
    └── <all distinct linked experiment runs>/...
```

The inventory excludes itself and binds every other regular file by portable
path, size, and SHA-256 digest. Bundle creation rejects symlink or non-regular
sources; required-inventory verification rejects missing, changed, duplicate,
or unlisted files.
The full scheduling, population, bookend, statistical, and assurance contract
is specified in [benchmark-ab.md](benchmark-ab.md).
