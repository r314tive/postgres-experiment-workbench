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
  For expected text starting with `--`, use `--expect=--literal`.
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

## Reading the comparison

With two settings, **What changed** compares the first plan to the second
in the order supplied. For the example, look for a Sort changing from
external merge on disk to quicksort in memory and fewer temporary writes
at the root. The space shown for a sort is not the volume of temporary I/O.
Shared reads do not necessarily imply physical disk access.

Node numbers are paths through the displayed tree. A change of operator,
relation, alias, index, join type, strategy, sort keys, or child count stops
matching below that point. The report compares executed nodes' rows per
loop, storage and hash batches, and reports loop changes separately. It
does not match equivalent expressions across reordered subtrees or compare
every predicate. If the strategy changes, a sort or hash operation may no
longer have a counterpart. The report identifies disk use and multi-batch
hashes in those branches by setting and node path. Only root counters
contribute to I/O and WAL comparisons.
Timing changes alone do not trigger a finding. If answers differ, inspect
the result before interpreting any plan changes.

The CLI, HTML and Markdown show up to 12 findings. JSON includes
`comparison.findings` with kind, node path and text, and `omitted` when
truncated. There is no comparison unless both plans were recorded. If the
second query fails after a complete first observation, the report keeps the
first plan and marks the check failed. SQL errors identify the setting and
stage when available. Replaying a verified archive regenerates the comparison from EXPLAIN,
including for earlier query archives. No server or network is needed.

## Did a worker execute this node?

An expected row can come from the leader even when the plan calls for
parallel workers. If you already have the JSON output of a single
`EXPLAIN (ANALYZE, VERBOSE, FORMAT JSON)`, inspect the node in that
execution. For example, if the root is Gather and its first child is the
scan in question:

    pgworkbench report query --explain plan.json --node 1.1

The root is `1`. Each subsequent number selects a child of `Plans`,
starting at 1. A path is local to one plan. Swap the arms of a
`UNION ALL` under a `LIMIT` and the first scan can still run once on
the same table with the same alias, but for `k > 120` instead of `k <= 8`.
Check which branch you are reading:

    pgworkbench report query --explain plan.json --node 1.1 --show-conditions

This prints the selected node's alias and any `Index Cond`, `Recheck Cond`,
`Hash Cond`, `Merge Cond`, `Join Filter`, `Filter`, `One-Time Filter` or
`TID Cond`. Add `--json` last for structured output. These expressions
can contain private values, so the default report omits them. Other
nodes may also restrict rows. Even matching conditions don't identify
a branch uniquely or prove that PostgreSQL evaluated an expression.

- **Executed** refers to loops, not rows. An empty scan can still run.
- **Worker executed this node: yes** usually comes from a positive loop
  count in that node's worker detail. The report labels the inference
  below separately. A worker launched elsewhere does not count.
- **No** requires evidence such as zero loops at the node, or a single
  execution of its enclosing Gather with no workers launched.
- **Unknown** means the available counters and plan structure don't settle
  the question. Aggregate loops alone don't identify the executor. A
  launch count after a rescan need not describe the earlier scans. A shared
  SubPlan can appear under just one of its callers, so the report does
  not use that caller's launch count to rule out worker participation.

One case doesn't need a per-worker counter. A root `Gather` with
`Single Copy: true` runs its input in the leader only if no worker launches.
If it ran once, planned and launched one worker, and its direct, non-parallel-aware
`Seq Scan`, `Index Scan` or `Index Only Scan` ran once with
`"Workers": []`, the worker ran the scan. The same empty array can appear when no worker
launched. Check the launch count, not the array alone.

There are two more ways to rule out a worker for an ordinary scan in a
complete, top-level PostgreSQL plan. In both, the Gather ran once:

- Under a parallel Append, the parent can report both leader and worker
  loops while a child shows `"Workers": []`. The detail on the parent
  establishes that PostgreSQL printed worker loops. The empty list on the
  scan then rules out worker execution there. An absent list is not an
  empty list. With I/O reporting, an unused slot can contain just a
  `Worker Number`; that alone is not evidence of execution.
- A nested loop can take its outer input from Gather and rescan its inner
  relation in the leader. A scan outside all Gather branches does not
  inherit the workers of its sibling. The report checks for explicit
  worker loops below the separate Gather before using this rule.

These inferences require the original, unabridged JSON. They do not cross
an InitPlan or SubPlan edge. An empty list without verbose counters, or
a plan without a visible Gather, is insufficient: PostgreSQL can hide
both the top Gather and worker detail. A worker can also initialize a
scan without executing it. No execution does not imply no buffer access.

For example, the same non-verbose plan can show two workers launched,
one loop over a particular table under Parallel Append, and an empty
worker list on that scan. In two runs of the same query, a worker read
all 320 rows of that table in one run and the leader read all 320 in the
other. The complete JSON was byte-for-byte identical. The correct answer
for that scan from either file alone is `unknown`. [Inspect the plan and
both traces](../research/review-bench/OBSERVATIONS.md) without a server.

By contrast, a single pass through `Gather` directly over a sequential
scan can show two scan loops but no per-worker detail. If the leader
could scan only once, at least one loop came from a worker. That argument
depends on the plan shape: a nested loop can rescan its inner child.
The report leaves attribution open in both cases. Adding `VERBOSE` to
a later run gives a new observation, not details of the earlier run.

Use the complete JSON from PostgreSQL 14 or newer. The reader rejects
duplicate keys, including repeated `Workers` groups in some older plans.
The command reads a regular file up to 8 MiB. It never connects to
PostgreSQL. The digest identifies the bytes, not their origin. This is
an observation from a supplied plan, not a verified archive or a test of
which process returned a particular row. The built-in scalar check still
disables parallelism and records its plan in a separate execution.

Append `--json` for the node path, counters and explanation. A successful
command means the report was produced; check `worker` for `yes`, `no` or
`unknown`. Invalid paths and contradictory counters on the selected node
are errors. Missing or inconsistent supporting evidence in another node
can leave the result unknown.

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
