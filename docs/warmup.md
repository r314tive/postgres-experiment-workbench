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

## Replay without PostgreSQL

Use the printed archive path. The binary can verify the archive and rebuild
the HTML outside a checkout, without starting PostgreSQL:

```bash
pgworkbench benchmark warmup verify --archive warmup.tar.gz --json
pgworkbench report warmup --archive warmup.tar.gz replay.html
```

The archive contains the run manifest, verdict and raw pgbench summaries
with process durations in `artifacts/warmup.json`. Replay checks the policy
against the experiment digest, recomputes each window and checks where the
trace stopped. It rejects extra probes, missing or unearned measurements
and inconsistent timings. The generic `run verify` status describes execution;
use the warmup verifier to distinguish stable from inconclusive.

Verification checks internal consistency, not who produced the archive.
Review run metadata and logs before sharing. The cluster stays local.
Run `make warmup-test` to check the native workflow and offline replay.
