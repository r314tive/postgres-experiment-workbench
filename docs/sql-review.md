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
