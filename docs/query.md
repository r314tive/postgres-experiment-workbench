# Check a query and compare plans

Run `make try-query` from a writable checkout with the [starter prerequisites](try-workbench.md).
In an unpacked build with the `query` command, run this instead:

```bash
./pgworkbench query sql/query-sort.sql --expect 10000 --work-mem 64kB,16MB
```

The example sorts 10,000 rows and counts them. Read the Sort node in each
plan. Look for an external merge with temporary writes at 64 kB and quicksort
in memory at 16 MB. The check asserts the count, not the sort method. The
[temp-spill experiment](../profiles/temp-spill/README.md) specifically tests
for a spill.

## Write a check

Save this as `group.sql`:

```sql
SELECT count(*) FROM smoke.items WHERE group_id = 9;
```

From the source checkout after `make pgworkbench`:

```bash
generated/bin/pgworkbench query group.sql --expect 100
```

The [small smoke table](../profiles/smoke/sql/00_setup.sql) has IDs 1–10,000,
`group_id = id % 100`, a 50-character payload and an index on each of
`id` and `group_id`. Timestamps are generated at setup. Use a deterministic
expression. No production connection, custom schema, extensions, or
privileged setup SQL are accepted by this shortcut. Use an experiment
profile for those setup steps on a disposable database.

- Supply a regular UTF-8 file up to 32 KiB starting with `SELECT` or `WITH`
  and whitespace. One final semicolon is optional. No other semicolons,
  backslashes or psql commands. Use **trusted** SQL: this is not a sandbox.
- Return one row with one non-NULL column. The comparison uses the value's
  PostgreSQL `::text` representation. An empty string is distinct from NULL.
  An omitted `--expect` leaves one result observational. Two settings must
  agree even without an expectation.
- Use one or two distinct `--work-mem` settings from 64kB to 64MB (default
  4MB). The settings run in the supplied order in one repeatable-read,
  read-only transaction as a separate non-login reader. JIT and parallel
  query are disabled. The probe sets a 10-second statement timeout,
  128 MB temp file limit and a 2 MiB result capture limit.
- Each setting executes the query twice: once for the value and once for
  `EXPLAIN (ANALYZE, BUFFERS, WAL, SETTINGS, TIMING OFF, FORMAT JSON)`.
  The second execution need not return the same value for volatile queries.
  It may benefit from earlier reads. Times describe those executions, not a
  speedup or a benchmark decision. Parent block counters include child work.

## Results and failures

The command prints its private directory under `generated/query.*`. It
exports a pack, chooses a loopback port and one-use password, ignores
inherited connection settings and the checkout's `.env`, and checks that
its own PostgreSQL has stopped. If startup or shutdown fails, inspect the
workspace and follow the [starter recovery steps](try-workbench.md#if-it-stops-early)
for that specific pack. Stopped cluster files remain in the workspace.

A wrong answer or SQL error returns nonzero. A completed check, including a
failed assertion, produces `report.html`, `report.md` and `query.tar.gz`.
Use `--json` for the status, observations, raw plans, report paths and archive
digest on stdout. Bootstrap errors may only have stderr and a nonzero exit.
The experiment's `artifacts/query.json` contains the input and observations;
the experiment specification binds the input digest. Do not include secrets.
SQL, literal values, errors, local paths and run logs can appear in the archive.

With the matching CLI and archive in the current directory:

```bash
./pgworkbench run verify --archive query.tar.gz
./pgworkbench report query --archive query.tar.gz replay.html
```

Neither command needs PostgreSQL, a scenario pack or Go. The second verifies
the archive and builds a new, script-free HTML file without running SQL.
Existing files are never replaced. `VALID` means the archive is internally
consistent, not that the SQL check passed. Inspect `status` as well. The
archive is not signed: compare its digest through a trusted channel before
relying on who produced it.
