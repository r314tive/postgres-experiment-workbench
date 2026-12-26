# PostgreSQL Experiment Workbench

A backfill can leave the right values in every row and still update
every row again on retry. Workbench runs your SQL on disposable PostgreSQL
clusters and checks both the committed values and the affected row counts.
A reviewer can inspect the results and compare the recorded SQL with the
migration in a pull request, without starting PostgreSQL.

## Quick Start

Use a **source checkout** for this example. The published `v0.1.37` binary
does not have the `review` command.

This example requires macOS and PostgreSQL 14 or newer. Put the server
tools (including `pg_config`), Bash 4+, Python 3 and the Go version pinned
in [`.go-version`](.go-version) on `PATH`. From the repository root:

```sh
go build -o generated/bin/pgworkbench ./cmd/pgworkbench
generated/bin/pgworkbench review --handoff examples/review/handoff.json
```

Open the file printed after `Summary:`. The [example plan](examples/review/handoff.json)
runs three trials, each on a fresh cluster:

| Trial | Expected result |
| --- | --- |
| Backfill | Two rows updated, `Custom` preserved, missing source skipped, zero rows updated on retry. |
| Competing writer | Waits on the same row, proceeds on a different row. |
| Retention | Deletes one row. The cutoff date and NULL survive both attempts. |

The report includes elapsed time and the cluster-wide WAL delta for each write.
These observations describe this fixture, not the cost on a production table.

Try changing the [backfill](examples/review/migrations/backfill.sql) predicate
in a copy of the example to `WHERE label IS NULL`. The last row has no
source value, so the retry writes NULL over NULL. The values still match,
but the command tags are `UPDATE 3` and `UPDATE 1`. Look for `Handoff: failed`.

Use only trusted SQL and synthetic data. Inspect the `Handoff archive:`
file before sharing it: it contains SQL, checks and results. Keep
`Private trial archive:` files local. See [SQL review](docs/sql-review.md)
for offline comparison, replay and how to interpret a missing result.

## Install without Docker

The native runner starts and stops its own cluster. If several PostgreSQL
versions are installed, set `PGWORKBENCH_NATIVE_BINDIR` to the absolute path
of the desired `bin` directory. For a basic installation check, run
[`make try`](docs/try-workbench.md) from the checkout.

For a standalone build, keep the binary beside its scenario pack and use
the documentation shipped with that build. Check the [installation guide](docs/quickstart.md)
and [platform matrix](docs/compatibility-matrix.md) for runtime requirements.

## Other experiments

- [Compare query plans](docs/query.md) with `make try-query` or
  [inspect warm-up](docs/warmup.md) with `make try-warmup`.
- [Write an experiment](docs/authoring-tutorial.md) or
  [choose a native or Docker runtime](docs/runtime-backends.md).
- [Run a benchmark](docs/benchmarking.md) and
  [compare paired trials](docs/benchmark-ab.md).
- [Command reference](docs/commands.md): profiles, topologies, workloads,
  datasets, diagnostics, reports and release checks.

## Status

`v0.2.7` candidate: not a published release. See the [changelog](CHANGELOG.md),
[CI](docs/ci.md), [release process](docs/release.md) and
[roadmap](docs/roadmap.md).

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) and
[NOTICE](NOTICE). Exact Go module checksums and retained upstream license and
attribution texts are recorded in [third_party/go-modules.json](third_party/go-modules.json).
Those modules support the source-pack schema test gate and are not linked into
the `pgworkbench` release binary; each release SBOM keeps test and runtime
dependency scopes separate.
