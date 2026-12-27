# Try a local PostgreSQL experiment

Run this from a trusted, writable checkout as an ordinary user. You need the
Go version in `.go-version`, Bash 4 or newer, Python 3.6+ and a PostgreSQL server
installation. Put the matching `pg_config` on `PATH`, along with `awk`, `sed`,
`realpath` and either `shasum` or `sha256sum`.

```bash
make try
```

In a trusted, writable unpacked release that includes the starter, run
`./scripts/try_workbench.sh` next to `pgworkbench` instead. It needs neither
Go nor Docker. If `pg_config` is missing or points to a client-only install,
set `PGWORKBENCH_NATIVE_BINDIR` to the absolute path of your trusted server
tools before running either command.

The starter prints a new private workspace under `generated/try.XXXXXXXX`.
It exports the built-in pack there, runs `doctor` and shows the expanded
plan. Look for runtime `native`, run ID `starter-smoke`, and metrics and
snapshots both set to `0`. The preview doesn't start PostgreSQL.
The starter uses the pack's `.env.example`, ignores the checkout's `.env` and
inherited database settings, and creates a separate cluster on a dynamic
`127.0.0.1` port with a one-use password. It never needs a running database.

The smoke experiment should find 10,000 rows in `smoke.items`. The starter
stops that cluster, checks its status, verifies the run, writes a report and
verifies a portable archive. Look for `PASS: smoke run and bundle verified`
and these files in the printed workspace:

- `report.md` summarizes the run.
- `pack/runs/starter-smoke/verdict.json` records the experiment outcome.
- `starter-smoke.tar.gz` holds the evidence. Check it again with
  `pgworkbench run verify --archive <path-to-archive>`.

Verification checks integrity, not whether the assertion passed. This smoke
does not qualify a benchmark host. The stopped cluster and logs stay in the
workspace. Another invocation creates a separate directory.

## If it stops early

The run has a five-minute timeout. On failure the starter attempts shutdown
and exits nonzero. A forced kill can skip cleanup. Keep the printed workspace
and inspect `pack/.tmp/native/single/runtime.state` before retrying cleanup.
If the recorded target matches and the trusted PostgreSQL installation is
unchanged, use the printed paths and port in place of the examples below:

```bash
(
  cd /path/to/generated/try.XXXXXXXX/pack || exit 1
  for action in down status; do
    env -i PATH="$PATH" ENV_FILE=.env.example PGWORKBENCH_RUNTIME=native \
      PGWORKBENCH_NATIVE_BINDIR=/path/to/postgresql/bin \
      POSTGRES_HOST=127.0.0.1 POSTGRES_PORT=49152 \
      ./scripts/runtime.sh "$action" single || exit 1
  done
)
```

Expect `state=stopped` or `state=not-initialized`. If the tools changed, state
is incomplete or shutdown cannot be confirmed, inspect that workspace before
proceeding. Do not reset the cluster or stop a system service. See the
[manual walkthrough](quickstart.md) for individual steps and Docker support.
