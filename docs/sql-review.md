# Review a SQL change

Does a cleanup keep rows on the cutoff after reconnecting? Does a backfill
preserve a manual edit on the second pass? Use a synthetic fixture and a
specific expected answer. This checks correctness, not throughput.

## Author

Tested on macOS arm64 with PostgreSQL 17.7. Use Bash 4+, Python 3, PostgreSQL
server tools on PATH (or set PGWORKBENCH_NATIVE_BINDIR to their absolute
directory) and the Go version in .go-version. From the repository:

    go build -o generated/bin/pgworkbench ./cmd/pgworkbench
    generated/bin/pgworkbench review examples/review/retention.json
    generated/bin/pgworkbench review examples/review/backfill.json

Run sequentially. Each invocation uses the native single-server runner,
a private workspace and a new cluster, then stops it. A stopped workspace
still consumes disk. Keep review.tar.gz and report.md before removing
disposable workspaces. Do not remove a cluster that failed to stop.

Only run trusted SQL. The role and statement timeout are not a sandbox.
Include only synthetic, shareable inputs. The archive includes checks, SQL,
results, logs, local paths and run metadata. Inspect it before sharing.
No directory of application files or connection settings is needed as input.

## Check the migration in a PR (macOS)

Put a review JSON at the root of the files you want to test. In each step
use either inline `sql` or `"sql_file": "migrations/fill.sql"`. The path is
relative to the JSON, not the current directory. Examples:
[batched DELETE](../examples/review/delete-files.json) and
[backfill](../examples/review/fill-files.json).

    generated/bin/pgworkbench review examples/review/fill-files.json

The runner reads each distinct file path once before starting PostgreSQL.
It uses that snapshot for every occurrence, records the SQL in the archive
and shows its relative name and SHA-256 at each step. The hash includes
the final newline. Use UTF-8 with LF, up to 32 KiB per file. The expanded
review still has to fit in 256 KiB. No glob expansion, hidden components,
absolute paths, parent traversal, symbolic links or hard links. Select a
trusted scenario directory. Do not edit inputs during capture or comparison.

With the archive saved as review.tar.gz and the current PR files on disk:

    generated/bin/pgworkbench report review --archive review.tar.gz --compare examples/review/fill-files.json

This works offline without PostgreSQL. Only the local JSON selects files.
Exit 0 means the scenario (including checks, limits and step order) and
the referenced file bytes match. It does **not** mean the recorded SQL
passed. A different file, missing step, unsafe path, invalid archive or
inline-only review returns nonzero. JSON formatting is immaterial. This
does not check unlisted files, Git history or the identity of the author.

## Did a retry touch rows?

An UPDATE can write the same values again. A check of the final values
alone cannot distinguish that from a no-op. Run these examples on macOS:

    generated/bin/pgworkbench review examples/review/backfill-rows.json
    generated/bin/pgworkbench review examples/review/purge-rows.json

The [backfill](../examples/review/backfill-rows.json) expects two rows on
the first UPDATE and zero on retry. In a copy of the example, change
`WHERE label IS NULL` to `WHERE id < 3` in migrations/backfill.sql.
The labels still match, but the retry fails with `UPDATE 2` instead of
`UPDATE 0`. The [DELETE](../examples/review/purge-rows.json) expects
`DELETE 2`, then `DELETE 0`.

Set `"expected_rows": 0` (or another nonnegative integer) alongside
`expected` in a step. Omit it for a value-only check. The runner captures
the PostgreSQL command completion tag via psql in that same execution,
not by running the migration twice. The named retry is a separate step.
The tag counts rows affected by the top-level statement, not changes in
values, trigger side effects, physical I/O, WAL or proof of COMMIT.
The separate SQL check still tests what a new session sees.

Counted steps must start with UPDATE or DELETE followed by whitespace.
Use one statement with an optional final semicolon. This conservative
mode rejects leading comments, WITH, RETURNING, colons and internal
semicolons even inside literals. Missing, extra or malformed tags and SQL
errors cannot pass. A valid but unexpected count produces a failed review.
The report reads command_tags by unique step name from artifacts/review.json.
The count expectation is included in source comparison and inline replay.

## Does another writer wait?

On macOS run `generated/bin/pgworkbench review examples/review/locks.json`.
The [scenario](../examples/review/locks.json) applies the same credit twice.
The first probe tries to update the same account; the second targets another
account. Only the credits persist. To see an unexpected conflict, change
the second probe to target account 1 but keep its independent expectation.

Add `probe_sql` and `expect_lock` to an UPDATE step with `expected_rows: 1`.
Both statements must be trusted, plain single-row UPDATEs subject to the
counted-statement restrictions above. The holder runs the migration once
inside an explicit transaction. A second session attempts the probe.
A third polls PostgreSQL for the two recorded PIDs:

- `blocked`: the probe is actively waiting on a lock and
  `pg_blocking_pids` identifies the holder as its sole blocker. The runner
  commits the holder, confirms the probe completed and rolls the probe back.
- `independent`: the probe has completed its UPDATE while the holder is
  still open. The runner checks its command tag before releasing the holder.
  An empty blocker list alone is insufficient. This does not exclude short
  waits elsewhere or establish independence under other schedules.

The normal postcondition runs in a fresh session after the rollback.
The report names the observed edge, execution order and source. Inspect
`artifacts/review.json` → `locks` by step name for session states and tags.
The deliberate hold is not a latency measurement. Only transactional effects
roll back; avoid sequence changes and external effects in the probe.

An observed conflict contrary to the expectation produces a failed review
with an archive. An incomplete observation cannot pass or produce a verified
review. Writer statements have a 5 s timeout, idle transactions 10 s and
the schedule 12 s overall. On error the runner disconnects the sessions.
Check the workspace log for the underlying SQL error. Offline comparison
includes the probe and expectation. Replay compares outcomes, not PID values.

## Read and repeat

Give the reviewer one review.tar.gz. With a trusted pgworkbench binary of
the same build, from a new directory containing that archive:

    ./pgworkbench report review --archive review.tar.gz
    ./pgworkbench report review --archive review.tar.gz --input

Both verify the archive before printing anything. Neither needs a checkout,
PostgreSQL or network access. A successful report command means the archive
verified, not that the SQL passed. Integrity does not authenticate the author.

To repeat, use a trusted installation with a matching scenario pack (can be
prepared separately with `pgworkbench pack export installed`). Do not install
scripts supplied by a review archive. Save the verified JSON in a new file,
read every SQL statement and check, and only then run the last command:

    ./pgworkbench report review --archive review.tar.gz --input > reviewed.json
    less reviewed.json
    PGWORKBENCH_ROOT="$PWD/installed" ./pgworkbench review reviewed.json

The export uses inline SQL even for file-backed steps. It needs no original
files and makes no claim that the local migration still matches. Use
`--compare` with the original archive for that question.

Compare the two reports. A repeat creates a new database, report and archive;
it never connects to the author's cluster. Use the same PostgreSQL version.

## Input and decision

The [retention](../examples/review/retention.json) and
[backfill](../examples/review/backfill.json) examples are complete inputs.
Provide a question, explicit limits and 1–32 uniquely named steps in one
UTF-8 JSON file (256 KiB maximum including canonical encoding).

- Each step runs its SQL in a new psql session as reviewer in schema review.
  SQL can contain multiple statements, not backslashes or psql commands.
  The session ends at EOF. An open transaction is not committed.
- A second session runs the check in a read-only transaction. Use one
  scalar SELECT without a trailing semicolon. Both SQL fields are limited
  to 32 KiB each. Use deterministic ordering and unambiguous representations.
- Expected is a nonempty string, not an expression. PostgreSQL text output
  must match exactly (one printable line, up to 4096 bytes). A missing row,
  SQL NULL, multiple rows or a query error cannot produce a verified pass.
  To test NULL explicitly, return a boolean such as SELECT label IS NULL ...
- A mismatch does not stop later steps. Read the first mismatch before
  attributing later differences to new causes. A completed mismatch returns
  nonzero and preserves a failed archive. An incomplete probe returns nonzero
  without a verified review. Check the printed workspace on setup failure.

For negative controls, change both resume calls and the repeat to
`batch(true)` in a copy of retention. ID 8 disappears. In backfill, remove
`AND label IS NULL` from both updates: the manual label becomes sam and
the counter increments again on repeat. Keep expectations unchanged.
The counters are application data, not physical write measurements.
The disconnect example tests visible rows after client exit, not a crash
inside a procedure. No run establishes production safety or concurrency behavior.
