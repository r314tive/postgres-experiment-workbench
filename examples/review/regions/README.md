# Did the update fill a blank or replace a manual choice?

Fill missing regions on site 7. A value someone already picked takes
precedence over the suggestion. Tenant 101 chose 88. The suggestion is 5.

Both migrations pass their own tests. Both report `UPDATE 0` on retry.
Which one preserves 88?

| SQL | First update | Retry | Region for 101/7 |
|---|---:|---:|---:|
| [Submitted](submitted/backfill.sql) | 2 | 0 | 5 |
| [Corrected](corrected/backfill.sql) | 1 | 0 | 88 |

## Check the same run twice

From the checkout root on macOS, with [Go and Make](../../../README.md#quick-start):

```sh
make pgworkbench
cd examples/review/regions
wb=../../../generated/bin/pgworkbench
"$wb" report review --handoff submitted/handoff.json --assess submitted/author.json --json
```

Expect `match`. Keep the archive and SQL. Change only the expected values
and affected row count:

```sh
"$wb" report review --handoff submitted/handoff.json --assess submitted/reviewer.json --json
```

Expect exit 1 and `contradicted`, with three differences: the first value,
the first update count, and the value on retry. One mistake, not three.
The handoff digest stays the same. Neither command starts PostgreSQL.

Now keep the [reviewer's plan](corrected/reviewer.json) fixed across two
runs. Use the submitted statement as the negative control:

```sh
"$wb" report review --handoff corrected/handoff.json --assess corrected/reviewer.json \
  --control submitted/handoff.json submitted/reviewer.json
```

Expect `Negative control: distinguished`. The two reviewer plans are
byte-identical. They resolve `backfill.sql` relative to their own directory.
The submitted plan's author expected 5; that is why the original verdict
was `passed`.

## Run the SQL yourself

In this directory, using a disposable database:

```sh
psql -X -d postgres -f compare.sql
```

[compare.sql](compare.sql) uses a temporary table and rolls back to the
same seed before trying the corrected statement. It prints the keys and
command tags directly. It does not check the saved archives.

For fresh handoffs on macOS with the PostgreSQL server tools installed:

```sh
"$wb" review --handoff submitted/author.json
"$wb" review --handoff corrected/reviewer.json
```

Use the two new `Handoff archive:` paths in place of the saved ones above.
Do not mix builds. Batch IDs and timestamps change; compare the rows and
decisions, not the archive bytes.

The saved runs used [b04983d](https://github.com/r314tive/postgres-experiment-workbench/commit/b04983d114fddaff483c0e0a5058797a9f38f929),
Go 1.26.12 and native PostgreSQL 17.7 (Homebrew) on macOS 26.6.2 arm64.
These are synthetic observations, not a blind review. The SQL says
nothing about locks, concurrency or any other input.
