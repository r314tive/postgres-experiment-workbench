# Go Migration

The workbench started as shell-first glue because most behavior is PostgreSQL,
Docker Compose, and external utilities. Go should replace the parts where shell
is weakest:

- structured env parsing;
- validation;
- report generation;
- artifact scanning;
- release packaging.

Current Go CLI:

```bash
go run ./cmd/pgworkbench profile list
go run ./cmd/pgworkbench profile show locks
go run ./cmd/pgworkbench profile validate
go run ./cmd/pgworkbench profile plan locks
go run ./cmd/pgworkbench profile plan --json locks
go run ./cmd/pgworkbench workload list
go run ./cmd/pgworkbench workload show pgbench/tiny
go run ./cmd/pgworkbench workload validate
go run ./cmd/pgworkbench workload plan pgbench/tiny
go run ./cmd/pgworkbench workload plan --json pgbench/tiny
go run ./cmd/pgworkbench workload bg status --json
go run ./cmd/pgworkbench dataset list
go run ./cmd/pgworkbench dataset show synthetic/items
go run ./cmd/pgworkbench dataset validate
go run ./cmd/pgworkbench dataset plan synthetic/items
go run ./cmd/pgworkbench dataset plan --json synthetic/items
go run ./cmd/pgworkbench diagnostics list
go run ./cmd/pgworkbench diagnostics show activity
go run ./cmd/pgworkbench patchset list
go run ./cmd/pgworkbench patchset show chaos/master
go run ./cmd/pgworkbench patchset validate
go run ./cmd/pgworkbench experiment plan smoke
go run ./cmd/pgworkbench experiment plan --json smoke
go run ./cmd/pgworkbench experiment plan --expanded smoke
go run ./cmd/pgworkbench experiment plan --json --expanded smoke
go run ./cmd/pgworkbench matrix plan --raw smoke
go run ./cmd/pgworkbench matrix plan --json smoke
go run ./cmd/pgworkbench topology inspect primary-replica
go run ./cmd/pgworkbench topology ps primary-replica
go run ./cmd/pgworkbench metrics plan
go run ./cmd/pgworkbench metrics plan --json
go run ./cmd/pgworkbench source plan pg-source/check
go run ./cmd/pgworkbench source classify generated/pg-source/<run-id>
go run ./cmd/pgworkbench workload run pgbench/tiny
go run ./cmd/pgworkbench workload run --json pgbench/tiny
go run ./cmd/pgworkbench utility-suite run-list
go run ./cmd/pgworkbench utility-suite run-show runs/utility-suites/<suite-run-id>
go run ./cmd/pgworkbench utility-suite run-bundle runs/utility-suites/<suite-run-id> generated/suite.tar.gz
go run ./cmd/pgworkbench utility-suite run-bundle --json runs/utility-suites/<suite-run-id> generated/suite.tar.gz
go run ./cmd/pgworkbench utility-suite run-verify runs/utility-suites/<suite-run-id>
go run ./cmd/pgworkbench utility-suite run-verify --json runs/utility-suites/<suite-run-id>
go run ./cmd/pgworkbench scan failures logs generated
go run ./cmd/pgworkbench report run runs/<run-id>
go run ./cmd/pgworkbench report compare runs/a runs/b
go run ./cmd/pgworkbench report compare --raw runs/a runs/b
go run ./cmd/pgworkbench report summary runs/repeats/<repeat-id>
go run ./cmd/pgworkbench report history runs/repeats/a runs/repeats/b
go run ./cmd/pgworkbench run list
go run ./cmd/pgworkbench run list --json
go run ./cmd/pgworkbench run list --status failed --limit 20
go run ./cmd/pgworkbench run show runs/<run-id>
go run ./cmd/pgworkbench run show --json runs/<run-id>
go run ./cmd/pgworkbench run bundle runs/<run-id> generated/run.tar.gz
go run ./cmd/pgworkbench run bundle --json runs/<run-id> generated/run.tar.gz
go run ./cmd/pgworkbench run verify runs/<run-id>
go run ./cmd/pgworkbench run verify --json runs/<run-id>
go run ./cmd/pgworkbench run verify --bundle <extracted-run-dir>
go run ./cmd/pgworkbench run verify --json --bundle <extracted-run-dir>
go run ./cmd/pgworkbench run write-manifest --run-dir runs/<run-id>
go run ./cmd/pgworkbench run write-verdict --run-dir runs/<run-id> --status passed --message 'experiment passed'
go run ./cmd/pgworkbench spec reference all
go run ./cmd/pgworkbench spec schema all
go run ./cmd/pgworkbench spec validate
make pgworkbench
make release-snapshot VERSION="${PGWORKBENCH_RELEASE_VERSION:?export PGWORKBENCH_RELEASE_VERSION}"
```

The shell scripts remain the compatibility layer for now. `make check` runs the
Go profile catalog commands, profile SQL planner, and Go failure scanner
alongside the existing shell tests.
Run reporting, comparison, summary, and history use `pgworkbench report`.
Env spec listing, display, and validation are covered by
`pgworkbench spec`. When a Go command matches shell behavior and is covered by
tests, Make targets can move to the Go implementation.
Run manifest and verdict writing uses the versioned Go contract. `auto` remains
a compatibility alias for Go; the former shell writer is rejected for v1
artifacts because it cannot bind portable identity and evidence digests.
Live run directory integrity checks are covered by `pgworkbench run verify`;
extracted bundles require `pgworkbench run verify --bundle` so removal of the
complete inventory cannot downgrade verification.
Run artifact discovery and summaries are covered by `pgworkbench run list|show`.
Run list supports status filtering and output limits for large local archives.
Run artifact bundles are covered by `pgworkbench run bundle`.
Utility-suite artifact discovery and integrity checks are covered by
`pgworkbench utility-suite run-list|run-show|run-bundle|run-verify`.
Env spec contracts can be rendered with `pgworkbench spec reference` and
`pgworkbench spec schema`.
Profile catalog Make targets now default to the Go CLI while the shell script
remains available as a compatibility path.
Workload and dataset catalog Make targets now default to Go `--raw` output,
which preserves the shell adapter list/show output shape.
Experiment, matrix, and topology catalog Make targets use the same Go `--raw`
compatibility path.
Diagnostic catalog Make targets now use Go for list/show while diagnostic
execution remains shell/`psql`.
The `-shell` reporting targets and the repeat and matrix scripts call the same
Go renderer. The wrappers keep caller-relative inputs (including paths in
`runs.tsv`), pack-relative output paths and raw comparison labels. Write
reports outside the input runs and series, using a new destination each time.
The wrappers prefer an executable path in `PGWORKBENCH_BIN`, then the binary
beside the pack. In a checkout with Go installed they build from source.
Without Go they can use `generated/bin/pgworkbench`. They never search
`PATH` for another `pgworkbench` or fall back to shell arithmetic.
Metrics sampler planning is available through `pgworkbench metrics plan` while
actual sampling remains shell/`psql` driven.
Experiment specs can be preflighted as execution plans with
`pgworkbench experiment plan`.
Use `pgworkbench experiment plan --expanded` to embed topology, dataset,
foreground workload, and background workload previews in the same dry run.
Use `--json` with either mode for machine-readable dry-run output.
Matrix specs can be preflighted as Markdown or JSON with
`pgworkbench matrix plan`; use `--raw` to preserve the shell matrix plan output
shape.
Workload and dataset specs can be listed, shown, and validated with
`pgworkbench workload` and `pgworkbench dataset`.
Workload specs can be preflighted as execution plans with
`pgworkbench workload plan`.
Dataset specs can be preflighted as load plans with
`pgworkbench dataset plan`.
Use `--json` with profile, workload, and dataset plans for machine-readable
previews.
Topology specs can be inspected with `pgworkbench topology inspect` without
starting Docker. Live Compose state can be parsed with `pgworkbench topology ps`
after a topology has been started.
Patchset metadata and PostgreSQL source-check planning can be inspected with
`pgworkbench patchset` and `pgworkbench source plan`; PostgreSQL source-check
artifacts can be summarized with `pgworkbench source classify`. The
clone/build/test runtime stays in shell.
Profile reset/run SQL can be preflighted with `pgworkbench profile plan`
without opening `psql`; use `--json` for external orchestration. Actual
profile execution stays in shell.
