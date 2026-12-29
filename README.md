# PostgreSQL Experiment Workbench

I ran a backfill twice. Did anything change the second time?

I looked at the labels. They were exactly the same.
Then I looked at the row counts:

```text
2. Apply: UPDATE 3 (expected 2)
3. Repeat: UPDATE 1 (expected 0)
```

So what did I update the second time?

In this example I tried to fill in missing labels with `lower(raw)`.
One contact had neither a label nor a source value. With
`WHERE label IS NULL` I can keep updating that row from NULL to NULL
for as long as I like.

I could have figured this out in `psql`. What I wanted was a way to hand
you the experiment at the point where I thought I was done with it.

I tried another predicate. It passed every check on the four contacts
I'd put in the table. Now suppose you ask me what happens if the source
is missing but somebody has already typed in a label.

I can run my experiment a thousand times and never find out.
You just gave me [the fifth row](docs/sql-review.md#the-fifth-row).

With that row in the table, the new predicate erased a manual label
on the first pass. The second pass reported `UPDATE 0`.

Workbench runs SQL on disposable PostgreSQL clusters. You can read the
queries, the checks and the results together, compare them with a pull
request, or change one thing and run the experiment again.

## Quick Start

This example runs on macOS from a **Git checkout**. The published
`v0.1.37` binary predates `review`. For other platforms, see the
[smoke test](docs/try-workbench.md).

You'll need the [pinned Go version](.go-version), Make, Python 3,
PostgreSQL 14+ server tools (including `pg_config`), `realpath` and
either `shasum` or `sha256sum`. Put Bash 5 ahead of the system Bash on
`PATH`. Run only trusted SQL on synthetic data.

From the checkout root:

```sh
make pgworkbench
generated/bin/pgworkbench review --handoff examples/review/handoff.json
```

The [checked-in SQL](examples/review/migrations/backfill.sql) includes
`raw IS NOT NULL`. Open the file printed after `Summary:`. You should see
`UPDATE 2` and `UPDATE 0`, with both manual labels intact. To reproduce the
failure above, remove the source check in a copy of the example and rerun it.

The [plan](examples/review/handoff.json) also tests a competing writer and
a deletion at a date boundary, each on a fresh cluster. Backfill and delete
steps record client time and cluster-wide WAL. The lock test deliberately
holds a transaction open, so it doesn't measure cost. Row counts require
a [plain UPDATE or DELETE](docs/sql-review.md#did-a-retry-touch-rows), without
`WITH` or `RETURNING`.

## Reviewing someone else's run

Try [two passing backfills](examples/review/regions/README.md) without
starting PostgreSQL. Both report `UPDATE 0` on retry. One overwrote a
manual assignment. Keep the run and change the expected answer.

Inspect the file printed after `Handoff archive:` before sharing it.
It contains SQL, checks and results. Keep `Private trial archive:` files local.

Save the archive as `generated/received.json`, separate from the input plan.
With a trusted binary of the same build, read the report without PostgreSQL.
On macOS you can also compare it with the proposed files in your checkout:

```sh
generated/bin/pgworkbench report review --handoff generated/received.json
generated/bin/pgworkbench report review --handoff generated/received.json --compare examples/review/handoff.json
```

A match means the files agree with the archive. Even if the run passed,
look for `5=Manual` next to **both** updates. The verdict uses the author's
expected answers. You can [replay the same SQL with yours](docs/sql-review.md#replay-on-macos).
If the author changed the SQL **and** the expected answer, [try the new SQL
with the old question](docs/sql-review.md#the-fifth-row).

What would make your test fail? Try a backfill that swaps two people's
labels. It writes the same number of rows and leaves the same set of labels.
`--assess` checks the observations against your plan. With a second run as a
[negative control](docs/sql-review.md#can-the-test-catch-a-mistake), it also
shows which trials caught the swap and which gave the same answers.

## Install without Docker

The native runner starts and stops its own cluster. If several PostgreSQL
versions are installed, set `PGWORKBENCH_NATIVE_BINDIR` to the absolute path
of the desired `bin` directory. For a basic installation check, run
[`make try`](docs/try-workbench.md) from the checkout.

For a standalone build, keep the binary beside its scenario pack and use
the documentation shipped with that build. Check the [installation guide](docs/quickstart.md)
and [platform matrix](docs/compatibility-matrix.md) for runtime requirements.

## Other experiments

- [How many waits are in 17 Lock samples?](research/wait-sampling/README.md)
  Recount a saved trace with Python or try two writers on your own
  disposable PostgreSQL cluster with `make try-wait-sampling`.
- [Who read the second table?](research/review-bench/OBSERVATIONS.md)
  Two runs, identical EXPLAIN output, different answers.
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
[NOTICE](NOTICE). [Third-party license details](third_party/go-modules.json).
