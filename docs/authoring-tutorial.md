# Scenario Authoring from a Release Archive

This path needs neither a Git checkout nor a Go toolchain. It uses the released
`pgworkbench` binary, a reviewed scenario pack, and a disposable native
PostgreSQL installation.

## 1. Extract and inspect the release

On an Apple silicon Mac, start in a new, writable directory with the
verified archive. Use a fresh shell with Bash 5 first on `PATH` and no
database or experiment overrides. Set `PGWORKBENCH_RELEASE_VERSION` to
the version on the archive, without the leading `v`. Stop on any error.

```bash
release_version="${PGWORKBENCH_RELEASE_VERSION:?export PGWORKBENCH_RELEASE_VERSION}"
tar -xzf "pgworkbench-${release_version}-darwin-arm64.tar.gz" &&
  cd "pgworkbench-${release_version}-darwin-arm64" &&
  export PGWORKBENCH_BIN="$PWD/pgworkbench" PGWORKBENCH_ROOT="$PWD" &&
  "$PGWORKBENCH_BIN" version &&
  "$PGWORKBENCH_BIN" pack validate &&
  "$PGWORKBENCH_BIN" compatibility show
```

Check the commit and the original pack ID, version and digest against the
release manifest. Record them before editing anything. The binary path
alone doesn't select the pack: a previous `PGWORKBENCH_ROOT` takes precedence.

Use a runtime-gated archive matching the host OS and architecture for this
native tutorial. The current ledger runtime-gates `darwin/arm64` and
`linux/amd64`; `darwin/amd64` and `linux/arm64` are compile/package-only and
must not be inferred to support this execution path. Use the `pg_config`
from a trusted PostgreSQL server installation:

```bash
PGWORKBENCH_NATIVE_BINDIR="$(pg_config --bindir)" &&
  export PGWORKBENCH_NATIVE_BINDIR &&
  "$PGWORKBENCH_NATIVE_BINDIR/postgres" --version &&
  "$PGWORKBENCH_BIN" doctor --runtime native
```

If `pg_config` is missing or selects a different installation, set
`PGWORKBENCH_NATIVE_BINDIR` to the absolute server bin directory instead.
Missing Go, Make, ripgrep or GitHub CLI may produce warnings. They are
optional here. Resolve any `FAIL` before continuing.

## 2. Create an editable pack

Use a new directory. If `pack init` fails, don't enter or edit an old lab.

```bash
"$PGWORKBENCH_BIN" pack init \
  --id my-postgres-lab \
  --version 0.1.0 \
  ../my-postgres-lab &&
  cd ../my-postgres-lab &&
  export PGWORKBENCH_ROOT="$PWD" &&
  "$PGWORKBENCH_BIN" pack validate
```

`pack init` copies a complete executable starter rather than a fragment. Keep
the original released binary in `PGWORKBENCH_BIN`; `PGWORKBENCH_ROOT` tells it
to use the edited pack.

## 3. Make one bounded scenario change

Create `experiments/my-smoke.env` in the editable pack with this setup-only check.
The `small` smoke setup recreates the `smoke` schema and inserts 10,000 rows:

```text
EXPERIMENT_NAME="my smoke"
EXPERIMENT_TOPOLOGY=single
EXPERIMENT_PROFILE=smoke
EXPERIMENT_PROFILE_SIZE=small
EXPERIMENT_PROFILE_SETUP=1
EXPERIMENT_ASSERT_TRUE_SQL="SELECT count(*) = 10000 FROM smoke.items;"
EXPERIMENT_METRICS=0
EXPERIMENT_SNAPSHOT=0
```

Review every host-shell hook before running a third-party pack. Pack validation
checks identity and path safety; it is not a sandbox.

## 4. Validate, plan, and execute

Choose an unused `run_id` on each attempt. Reusing an ID leaves the old
verdict in place.

```bash
run_id=authoring-smoke
"$PGWORKBENCH_BIN" pack validate
"$PGWORKBENCH_BIN" spec validate experiment my-smoke
PGWORKBENCH_RUNTIME=native EXPERIMENT_RUN_ID="$run_id" \
  "$PGWORKBENCH_BIN" experiment plan --expanded my-smoke
```

Record the edited pack digest separately. Check the run ID,
`TOPOLOGY_RUNTIME=native`, and `NATIVE_DATA_DIR` under
this pack's `.tmp/native/single/` before starting PostgreSQL:

```bash
"$PGWORKBENCH_BIN" experiment run \
  --runtime native \
  --run-id "$run_id" \
  my-smoke
```

Even if the run fails, stop and check this pack's cluster from
`my-postgres-lab` with the same native tools and settings:

```bash
PGWORKBENCH_RUNTIME=native ./scripts/runtime.sh down single
PGWORKBENCH_RUNTIME=native ./scripts/runtime.sh status single
```

Expect `state=stopped` and the same `data_dir` as in the plan. An early
failure may leave `state=not-initialized` and no run directory.

## 5. Bundle and independently re-verify

Continue only if this attempt produced `runs/$run_id/verdict.json`. Look for
`"status": "passed"` there. A failed experiment can pass both integrity checks.

```bash
"$PGWORKBENCH_BIN" run verify "runs/$run_id"
"$PGWORKBENCH_BIN" run bundle \
  "runs/$run_id" \
  "generated/$run_id.tar.gz"

"$PGWORKBENCH_BIN" run verify --archive "generated/$run_id.tar.gz"
```

A successful required-inventory verification proves internal consistency and
completeness of this recorded run bundle.
It does not make the workload representative, authenticate an unsigned bundle,
or establish safety for production. See [assurance-boundary.md](assurance-boundary.md).

## Acceptance checklist

- `pack validate` reports the intended pack id, version, and digest.
- The expanded plan contains only reviewed workloads and hooks.
- The run verdict is `passed` and `run verify` passes.
- The portable archive passes `run verify --archive` independently of the
  original run directory.
- Native status confirms `state=stopped` for this pack's `single` cluster.
