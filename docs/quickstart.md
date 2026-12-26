# First experiment: plan, run, verify, and stop

Here to review a migration? Start with [SQL review](sql-review.md).
For a first look at the runtime itself, continue below.

This walkthrough runs one disposable `smoke` experiment, checks its recorded
result, and verifies a portable bundle. It is a correctness smoke, not a
performance benchmark or qualification of your host. It does not attach to an
existing PostgreSQL service.

For a single command that includes shutdown, use [`make try`](try-workbench.md).
The steps below are for choosing a runtime and controlling its lifetime yourself.

## 1. Choose an installation

### Release archive: no Go or Git required

Use a release archive matching your host and follow that release's bundled
documentation. The commands on a development branch may not exist in older
published binaries. The current compatibility ledger declares `darwin/arm64`
and `linux/amd64` as runtime-gated; `darwin/amd64` and `linux/arm64` are
compile/package-only. A declared gate is not evidence that a particular release
passed it. Check the chosen release's compatibility evidence before execution.

After extracting its archive, open the directory containing both `pgworkbench`
and `pgworkbench-pack.json`, then:

```bash
export PGWORKBENCH_BIN="$PWD/pgworkbench"
export PGWORKBENCH_ROOT="$PWD"
"$PGWORKBENCH_BIN" version
"$PGWORKBENCH_BIN" pack validate
"$PGWORKBENCH_BIN" compatibility show
```

Keep the binary beside its pack. See [installation](../README.md#install-without-docker)
and [scenario packs](scenario-packs.md).

### Source checkout

From the checkout root, with the Go version pinned in `.go-version`:

```bash
make pgworkbench
export PGWORKBENCH_BIN="$PWD/generated/bin/pgworkbench"
export PGWORKBENCH_ROOT="$PWD"
"$PGWORKBENCH_BIN" version
"$PGWORKBENCH_BIN" pack validate
```

The remaining CLI commands are the same for either installation. A source
build is not a published or qualified release candidate merely because it
runs this example.

## 2. Select the disposable runtime and check prerequisites

The shell helpers require Bash 4 or newer. On macOS, put an installed current
Bash ahead of the system Bash on `PATH`.

Choose one backend and keep that selection throughout the walkthrough:

```bash
export PGWORKBENCH_RUNTIME=docker
"$PGWORKBENCH_BIN" doctor --runtime "$PGWORKBENCH_RUNTIME"
```

Docker needs a running daemon and Docker Compose. Alternatively, use native
PostgreSQL server/client tools installed in one trusted directory:

```bash
export PGWORKBENCH_RUNTIME=native
export PGWORKBENCH_NATIVE_BINDIR=/absolute/path/to/postgresql/bin
"$PGWORKBENCH_BIN" doctor --runtime "$PGWORKBENCH_RUNTIME"
```

Replace the native path with your installation before running the command.
Native mode creates a workbench-owned cluster beneath `.tmp/native/single`;
Docker uses the current pack's Compose project. Use a dedicated pack directory
and the default disposable configuration for this first run. Stop on a failed
doctor check and resolve it before execution. A passing doctor checks
prerequisites and target guards, not benchmark clocksource/governor acceptance.
See [runtime configuration](runtime-backends.md).

## 3. Preview and run

The preview starts no runtime:

```bash
"$PGWORKBENCH_BIN" experiment plan --expanded smoke
```

Check for topology `single`, config `default`, profile `smoke`, and workload
`sql/smoke-run`. Then execute with an explicit, unused run ID:

```bash
"$PGWORKBENCH_BIN" experiment run \
  --runtime "$PGWORKBENCH_RUNTIME" --run-id quickstart-local smoke
```

The command prints the run directory and terminal verdict. The expected smoke
verdict is `passed`; its assertion checks 10,000 rows in `smoke.items`. Run
artifacts live under `runs/quickstart-local/`; supporting local state also uses
`.tmp/`, `logs/`, and `generated/`. Use a different ID for another attempt;
do not delete or edit existing evidence just to rerun this command.

From a source checkout, `make quickstart-plan` previews the plan, and
`make quickstart QUICKSTART_RUN_ID=quickstart-local` combines execution,
verification, and reporting. Use that target instead of the explicit run above,
not after it with the same ID. It does not stop the runtime when finished.

## 4. Inspect the result and export evidence

```bash
"$PGWORKBENCH_BIN" run show runs/quickstart-local
"$PGWORKBENCH_BIN" run verify runs/quickstart-local
"$PGWORKBENCH_BIN" report run \
  runs/quickstart-local generated/quickstart-local-report.md
"$PGWORKBENCH_BIN" run bundle \
  runs/quickstart-local generated/quickstart-local.tar.gz
"$PGWORKBENCH_BIN" run verify --archive generated/quickstart-local.tar.gz
```

Read `verdict.json`, `generated/quickstart-local-report.md`, and the retained logs.
Keep new files outside the recorded run. Artifact verification
and the experiment verdict answer different questions: a correctly recorded
failed experiment can pass integrity verification. Verification must not be
interpreted as changing its failed verdict to success.

The standalone CLI can verify a Workbench run or study archive on Linux or
macOS without a checkout, PostgreSQL, or an external extractor. It checks the
archive structure and required inventory in a private directory and removes
the directory afterwards. Use `--json` for the verification result, including
the recorded status for a valid bundle.

Direct verification accepts one gzip member with one root and regular files
and directories only. Limits: 256 MiB compressed and per file, 1 GiB for the
expanded tar stream, 65,536 entries including implicit directories, 64 levels,
4,096 bytes per path and 16 MiB of paths in total. For a larger bundle you
created or trust enough to extract, use a fresh directory and preserve archived
permissions:

```bash
quickstart_verify_dir="$(mktemp -d)"
tar -xpzf generated/quickstart-local.tar.gz -C "$quickstart_verify_dir"
"$PGWORKBENCH_BIN" run verify --bundle \
  "$quickstart_verify_dir/quickstart-local"
```

Required-inventory verification checks the relocated bundle, not the original
absolute run path. It does not authenticate an unsigned sender or prove
production safety. Keep the archive and extracted evidence until your review
is complete; see [the assurance boundary](assurance-boundary.md).

## 5. Stop only this runtime

Run cleanup from the same pack or checkout that owns the runtime, with the
same environment file, backend, ports, and trusted native installation used
above. `PGWORKBENCH_ROOT` selects the CLI pack; it does not redirect a lifecycle
script located in another pack.

From an extracted release or an editable pack:

```bash
PGWORKBENCH_RUNTIME="$PGWORKBENCH_RUNTIME" ./scripts/runtime.sh down single
PGWORKBENCH_RUNTIME="$PGWORKBENCH_RUNTIME" ./scripts/runtime.sh status single
```

From a source checkout, the equivalent commands are:

```bash
make runtime-down PGWORKBENCH_RUNTIME="$PGWORKBENCH_RUNTIME" TOPOLOGY=single
make runtime-status PGWORKBENCH_RUNTIME="$PGWORKBENCH_RUNTIME" TOPOLOGY=single
```

Native status should report `state=stopped` or `state=not-initialized`; Docker
status should show no running service for this project. `down` stops the
runtime but retains native data or Docker volumes and does not delete run
evidence. `reset` is not a cleanup shortcut: it recreates disposable state and
starts PostgreSQL again. Do not use global Docker pruning or broad directory
deletion to finish this walkthrough.

If execution fails, inspect `run show`, `run verify`, and the logs when a run
directory exists, and still check cleanup. A failure before reservation may
leave no run directory; a storage failure or forced process kill may leave
unfinished evidence. Never label either case a successful experiment. If a
lifecycle helper refuses unmanaged/incomplete state or the selected native
tools have changed, stop and inspect the exact owned target instead of
bypassing its guard or executing a rejected binary.

## Next step

Use the [release-archive authoring tutorial](authoring-tutorial.md) to copy a
pack, change one assertion, and produce a bundle another person can verify.
For benchmark design consumption, start with
[offline study preflight](benchmark-study.md) and the separate
[execution and transport contract](benchmark-study-execution.md). Those
commands have their own calibration and qualification requirements; passing
this smoke does not satisfy them.
