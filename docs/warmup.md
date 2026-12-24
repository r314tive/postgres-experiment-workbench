# Does local throughput settle?

Run `make try-warmup` from the checkout. On macOS, point at one PostgreSQL
installation with server tools and a matching `pgbench`, for example:

```bash
make try-warmup PGWORKBENCH_NATIVE_BINDIR=/opt/homebrew/opt/postgresql@17/bin
```

By default the command uses `pg_config --bindir`. It starts a fresh native
cluster on loopback, initializes scale 1 in a private schema and runs
select-only transactions with one client, one thread and the simple protocol.
It skips vacuum. Each invocation gets its own directory under
`generated/warmup.*`, including the stopped cluster. No existing database,
connection string, workload file or Docker service is needed.

## Read the result

- **stable**: the first qualifying sequence ends warmup. A separate
  two-second pgbench process measures TPS. None of the warmup samples
  contribute to that number.
- **inconclusive**: the probe budget ran out. There is no measurement.
  Look at the slope and CV columns in `report.html` to see which limit
  was exceeded or whether the final streak was too short.
- **failed**: the dataset changed, its checks could not finish, or the
  driver failed. No TPS is published. If a valid failure archive was
  written, it contains the checkpoints collected before the failure.
- A driver error, incomplete trace or failed verification returns a nonzero
  exit code. Both completed outcomes above return zero. In automation, use
  `--json` and check `status` before reading `result.measured_tps`.

This checks one short local workload. A flat window does not show that the
host was quiet, that the cache is fully warm or that one build is faster.
The diagnostic does not qualify a host or change existing benchmark runs.

## Set the limits before startup

These are the defaults:

```bash
generated/bin/pgworkbench benchmark warmup --json \
  --min-seconds 5 --max-seconds 15 --window 4 --consecutive 2 \
  --max-slope-pct 5 --max-cv-pct 10
```

Each probe is a new one-second process. Seconds count nominal probe time,
not startup costs or gaps between processes. TPS excludes connection time.
At probe 5, the first eligible window covers probes 2–5. At probe 6 the
window covers 3–6. If both pass, measurement starts after probe 6.
A failed window resets the streak. A streak completed on the last allowed
probe still counts.

Slope is the least-squares trend of TPS against probe number, divided by
the window mean and expressed as a percentage per probe. CV is the population
standard deviation divided by the same mean, in percent. Both absolute
slope and CV must be at or below their limits.

Use 2 ≤ window ≤ min seconds, at least two consecutive windows, and
min seconds + consecutive − 1 ≤ max seconds ≤ 60. Both percentage limits
must be finite and between 0 and 100.

## What counts as the same dataset?

The v2 diagnostic checks all four scale-1 pgbench tables before warmup, at the
end of warmup (before any measurement), and again after a measurement.
The first snapshot must match the declared seed: 100,000 accounts, one branch,
10 tellers and no history, with the expected columns, primary indexes and
seed values. Each snapshot records counts and digests for the layout,
indexes, installed extensions and rows that violate the seed invariants.
Table rows do not leave PostgreSQL.

Each checkpoint also records cumulative, transactional counters. Statement
triggers detect writes to the four tables, and an event trigger counts DDL
commands that PostgreSQL reports to `ddl_command_end` in the disposable
database. The counters catch committed changes even if the ending snapshot
matches the first. Rolled-back work does not count. A change at the end of
warmup prevents measurement; a change at the final checkpoint discards the
sample. Both cases are failures, not inconclusive runs.

These are checks for this workload on a cluster owned by the diagnostic,
not an audit trail against a privileged user or a statement about physical
page layout. Scans can warm caches and run outside the timed probes.
Do not compare v1 and v2 as if they were the same timing protocol.

## Observe host activity on macOS

After building the CLI, opt in with:

```bash
generated/bin/pgworkbench benchmark warmup --host-series
```

This writes a v3 archive. Without the flag, collection retains v2 behavior.
A v3 run reads the host before warmup, and samples every 500 ms during
warmup, during measurement if any, and in a separate two-second recovery
window after the final dataset checkpoint. The final host snapshot follows
that window. Failed runs retain available dataset checkpoints but do not
publish partial host summaries.

The report includes the peak sampled one-minute load average and the
increase in cumulative pageouts and swapouts between the first and last
in-phase readings. Counts are pages, not bytes. No root privileges are
needed. Coverage is incomplete with fewer than two samples, a gap upper bound
over 1.25 seconds, or a read longer than 500 ms. A missing metric is not a
zero, and a counter reset suppresses its delta. A read that crosses a phase
boundary does not count in either phase.

Recovery reports an observed increase, no observed increase, or insufficient
information. A two-second window cannot show that the one-minute load average
has returned to baseline. The series describes host-wide activity: it cannot
attribute noise to PostgreSQL, certify a quiet host, or qualify a TPS
comparison. Sampling has its own cost. Do not mix v2 and v3 timing results
as if collection were identical.

## Replay without PostgreSQL

Use the printed archive path. The binary can verify the archive and rebuild
the HTML outside a checkout, without starting PostgreSQL:

```bash
pgworkbench benchmark warmup verify --archive warmup.tar.gz --json
pgworkbench report warmup --archive warmup.tar.gz replay.html
```

The archive contains the manifest, verdict and `artifacts/warmup.json`.
Successful diagnostics retain raw pgbench summaries and process durations.
Replay checks the policy against the experiment digest, recomputes each
window and checks where the trace stopped. For v2 it also checks the seed,
journal order, counters, snapshot digests and phase intervals. For v3 it also
checks the host bookends and phase ownership and recomputes coverage from the
original observations. Host collection requires macOS; replay does not. V1 archives
remain readable with no dataset claim. The generic `run verify` reports
execution status; the warmup verifier distinguishes stable, inconclusive
and failed diagnostics.

Verification checks internal consistency, not who produced the archive.
Review run metadata and logs before sharing. The cluster stays local.
Run `make warmup-test` to check the native workflow and offline replay,
including restored writes, a temporary index, and a same-count data change
after the measurement gate.
On macOS, `make warmup-host-test` independently checks phase coverage,
counter deltas and offline replay.
