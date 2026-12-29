# Review a SQL change

Does a cleanup keep rows on the cutoff after reconnecting? Does a backfill
preserve a manual edit on the second pass? Use a synthetic fixture and a
specific expected answer. This checks correctness, not throughput.

Start with a [handoff](#hand-off-a-change-for-independent-review) if
someone else will review the run. For a single local scenario, see
[standalone reviews](#standalone-reviews).

Run trusted SQL on synthetic data only. The role and statement timeout
are not a sandbox. Each trial starts a fresh local cluster and stops it.
A stopped workspace still takes up disk space. Do not remove a cluster
that failed to stop.

## Hand off a change for independent review

Creating or replaying a handoff requires macOS, even for inline SQL.
File-backed comparisons also require macOS. The example uses PostgreSQL
14+ for WAL measurements. Published v0.1.37 predates SQL review.
Use a checkout or an unpacked macOS build that includes this example.
See the [build requirements](../README.md#quick-start).
Tested locally on macOS arm64 with PostgreSQL 17.7. From a Git checkout:

    make pgworkbench
    generated/bin/pgworkbench review --handoff examples/review/handoff.json

From the root of an unpacked macOS build (no Git or Go required):

    export PGWORKBENCH_ROOT="$PWD"
    ./pgworkbench review --handoff examples/review/handoff.json

To edit a copy, run `./pgworkbench pack init` with a new directory outside
the package. Set PGWORKBENCH_ROOT to that absolute directory and use the
plan under its examples/review directory. Keep using the original binary.

The [plan](../examples/review/handoff.json) maps trial IDs to ordinary review
scenarios. Use 1–8 lowercase IDs (start with a letter, then letters, digits,
hyphens or underscores; 48 characters maximum). SQL paths are relative to
the plan. All inputs are read before any SQL runs. Trials run alphabetically,
each on a fresh native cluster. The example uses three:

| Trial | What to check |
| --- | --- |
| backfill | Two labels filled, IDs 3 and 5 keep their manual labels. ID 4 stays NULL. Retry affects zero rows. Inspect both WAL windows. |
| contention | Same backfill file, different fixture. The same row blocks; the populated row remains writable. No timing claim. |
| retention | DELETE removes only ID 1. ID 2 at the cutoff and ID 3 with NULL survive. Retry affects zero rows. No lock claim. |

Only `Handoff archive:` identifies the complete **handoff.json**. It lives
in the first workspace alongside handoff.md. Inspect it before sharing.
Keep it byte-for-byte. Never send a `Private trial archive:` file, even if
the run stopped before printing the final summary.

New v3 handoffs contain verified, reduced run bundles (4 MiB each maximum)
encoded in JSON. The local review.tar.gz and logs are private. The shared
copy omits stdout, scan logs and arbitrary files. It replaces the absolute
spec path, local pack name and free-form verdict message with portable
values. Non-numeric version labels become unverified. It retains the pack
digest, engine commit, platform, PostgreSQL version, timestamps, session
and cluster observations. Identity, verdict bindings and inventory are
recomputed for the portable copy. Use the same build to verify it.

**Not a secret scanner.** SQL, comments, relative filenames, expectations,
probe statements and observed values are preserved verbatim. Use synthetic
inputs only. Read both the report and the exported plan. Do not send an
old v1 handoff: it can contain personal paths and raw logs. It remains
readable. You can still inspect, compare and reassess v1 and v2 observations.
For a negative control, inspect the SQL and run both plans again to record
the conditions in v3. Changing the version label cannot supply missing data.
Each run binds the trial ID, fresh batch identity and full plan to its
experiment spec. This detects substitutions, not a dishonest producer
rebuilding all evidence. Authenticate the sender separately.

A mismatch doesn't stop the remaining trials. The command exits nonzero,
but a complete record of a failing run looks like this:

```text
Handoff: verified
Recorded verdict: failed
```

If a trial is unavailable (for example setup failed or a lock was not
observed), no complete handoff is reported. Inspect that workspace's log.
Do not treat an individual review.tar.gz as proof of the whole plan.

### Read a handoff without PostgreSQL

In a new directory, put a trusted binary of the same build and the received
archive, named `received.json`. You don't need a checkout or a scenario pack.

    ./pgworkbench report review --handoff received.json

For a comparison on macOS, add your own copy of the proposed plan (named
`plan.json`) and its `migrations/` directory. Keep both files separate:
the example input and the author's output are both called `handoff.json`.

    ./pgworkbench report review --handoff received.json --compare plan.json

Read these as three separate answers:

- `Handoff: verified` — the record is complete and internally consistent.
- `Declarations and SQL: match` — `--compare` found the same plan and SQL
  in your local files, including the author's expected answers.
- `Recorded verdict: passed` — that run passed those checks. Are they the
  checks you would have written?

Reporting a valid failure exits zero. So does comparing it with matching
files. Neither command reruns the SQL.

Look at the values next to the row counts. In the retention trial, ID 2
is exactly on the cutoff. Did it survive?

```text
2. Apply: DELETE 1 (expected 1); observed "{2,3,4}"
3. Repeat: DELETE 0 (expected 0); observed "{2,3,4}"
```

The summary shows each counted statement, any value mismatch and the final
check. The quoted text comes from the check query, not the command tag.
If the values disagree, the summary gives the first differing character
(counting from 1). Long values are shortened around that point. The trial
steps below include the full strings, fixture SQL, predicates and checks.
The underlying record is
`review/artifacts/review.json` inside each embedded trial archive.

Comparison requires identical declarations and SQL. It cannot tell whether
the plan covers every case. Review changes to the fixture and expectations
alongside the migration. See [the fifth row](#the-fifth-row) below.

On a mismatch, `--compare` names the differing fields on stderr and exits 1.
It compares steps by position within each trial, using the recorded names.
After a reorder or insertion, check the order first. A change to `sql`
means the statement bytes differ; `sql_file` means a different file path
or a switch between a file and inline SQL. Either breaks a match.

### Can the test catch a mistake?

Try the [three-row backfill](../examples/review/regions/README.md) with
two saved handoffs and a separate psql check. One update replaces a manual
value, the other leaves it alone.

Suppose I accidentally assign Ada's label to Lin and Lin's to Ada. A check
that sorts the labels without their IDs still gets the right answer. What
would convince you that your check catches this mistake?

Write down what you expect **before** reading the results. Keep that plan
outside the proposed change, for instance in an earlier commit. Give it
the exact SQL under review. In CI, take the plan and fixtures from a
trusted revision and replace only the migration file with the proposed
SQL. Otherwise an edit to the SQL and its expected result can pass together.
To check the observations against that plan offline:

    ./pgworkbench report review --handoff received.json --assess proposed/plan.json

The recorded verdict stays put. `Local expectations: contradicted` names
the step and shows the expected and observed text, command tag or lock
outcome. For multiple differences, the report counts affected steps
and trials separately: a wrong value and a wrong row count can come from
the same statement. If the first mismatch is a long value, a preview
locates the first differing character. The full values follow.
A local match can coexist with a recorded failure and vice versa.
`Expectations: unchanged` means the answers agree with the author's.
Neither agreement nor a different answer establishes who wrote the plan
or when. Unlike `--compare`, this output may contain row values.

Only the answers may differ: `expected`, an existing `expected_rows` and
`expect_lock` for the same probe. Keep the question, limits, trials,
step order and names, file paths, SQL, checks and measurements fixed.
If you change what was observed, rerun the plan. A new check cannot
recover a column that the original query never returned.

For scripts, ask for a decision without printing SQL, row values or paths:

    ./pgworkbench report review --handoff received.json --assess proposed/plan.json --json

```json
{"format":"pgworkbench-review-assessment-v1","recorded_verdict":"failed","decision":"match","differing_fields":0}
```

This example shows just the verdict fields. The run failed the author's
checks but satisfied the local ones. Two digests identify the comparison:

- `handoff_digest` is the SHA-256 of the exact archive bytes.
- `local_plan_digest` covers the resolved plan: declarations, expected
  answers, relative file names and SQL contents. Moving the directory or
  reformatting the JSON leaves it unchanged. Editing a referenced SQL
  file changes it, even when the JSON file stays the same.

Keep the handoff, the local plan directory (including every referenced SQL
file), the binary version and the complete JSON response. A plan exported
with `--input` loses file provenance and cannot replace that directory.
Move the files elsewhere, rerun the same command offline and compare the
entire JSON response. The digests identify inputs, not authors or dates.
To see all observations and command tags, run the report without `--assess`.

Keep stdout separate from stderr. Only `match` exits zero. On exit 1, check for
a complete JSON object of the format above **before** interpreting the result:

- `contradicted`: at least one observation disagrees with a local answer.
- `not_comparable`: the plan asks a different question or changes the
  experiment. The count is null because no answers were compared.
  `incompatible_fields` lists only the fields that prevent comparison,
  not edits to the expected answers. To see both, use `--compare`. For example,
  `["check"]` means the saved observation cannot answer the new check;
  `["sql"]` means the SQL bytes differ. Use the text report for locations.
- `inconclusive`: a trial failed outside its recorded checks. A failed
  workload, a log scan failure or an abnormal probe exit takes precedence
  over any agreement or disagreement with the local answers. A saved
  value can survive a process failure. The review probe normally exits
  0 for agreement or 1 for a mismatch with complete observations.

An unreadable or invalid archive or plan yields no decision. Never treat a
nonzero exit alone as a contradiction. The count is of differing fields,
not independent defects: one lost row can affect both the initial check
and the retry. This mode does not accept `--control`; use the text report
below for a two-run comparison.

Now try a **negative control**. In two separate directories, `proposed/`
and `control/`, keep identical copies of the [example](../examples/review/handoff.json)
as `plan.json`, with only the backfill trial. Keep the original
`migrations/backfill.sql` in the first. In the second, replace that file
with the [swapped-label SQL](#right-row-count-wrong-people). Do not change
the expected answers. Run each plan once using the same macOS package:

```sh
./pgworkbench review --handoff proposed/plan.json
./pgworkbench review --handoff control/plan.json
```

The control should exit 1 **with a verified handoff**. A setup error is
not a counterexample. Copy the two files printed after `Handoff archive:`
to `received.json` and `control.json` respectively. Then run offline:

```sh
./pgworkbench report review --handoff received.json --assess proposed/plan.json \
  --control control.json control/plan.json
```

Both statements update two rows and then zero. The first run meets your
expectations. The second returns `1=lin,2=ada` where you expected
`1=ada,2=lin`. Look for `Distinguished in: backfill`. The last line is
`Negative control: distinguished`. You choose the bad SQL; Workbench
does not determine whether it is wrong.

Try a weaker check in both plans, on all three steps:

```sql
SELECT string_agg(coalesce(label,'-'), ',' ORDER BY coalesce(label,'-') COLLATE "C")
FROM contacts
```

Expect `-,-,-,Custom,Manual` after seeding and `-,Custom,Manual,ada,lin`
after each update. Rerun both plans and use the new archives. Both now
pass. The pair returns `Negative control: not distinguished` and exits 1.

The two controls for comparison are the **local** plans. Only one
file-backed, counted UPDATE or DELETE after the first step may differ,
including repeated uses of that file. Keep its path and operation fixed.
Use distinct v3 batches with matching PostgreSQL versions, architectures
and known engine commits. If a control step outside the migration also
disagrees, even a later check of the same missing row, the pair is not
comparable. For a comparable pair, a candidate that contradicts its own
plan makes the result inconclusive. You still see each archive's differences
from its own plan. This is not a timing or WAL comparison.

The report compares two more digests per trial. **Setup files** covers
`.env.example`, the default postgresql.conf, the single topology and the
smoke profile's profile.env and 00_setup.sql. The full pack digest also
includes the trial-specific spec, so even identical repeats can have
different pack digests. **Initial session settings** covers DateStyle,
TimeZone, IntervalStyle, standard_conforming_strings, server and client
encodings, and database collation and character classification (datcollate
and datctype), sampled as the review role before seeding. A difference
in either digest makes the pair `not comparable`. The report says which
changed. Run both plans from the same unmodified pack. A comment-only
edit to the setup file also changes its digest.

These are narrow checks. They don't compare every server setting, track
changes made by the SQL, or show that the same rows were selected. Check
the actual seed values, especially dates, keys and pre-existing labels.
If the seed randomly chooses one key, 1 or 3, then `k < 2` and `k <= 2`
always agree on the same input. A row count of one hides the difference
between starting with 3 and starting with 1. Record the key *before*
deleting anything.

Without a control, exit 0 means the observations match the local plan.
With a control, exit 0 also requires a mismatch on the control migration
in **at least one** trial. Read both lists when the result is mixed:

```text
Distinguished in: boundary
Not distinguished in: after, before
```

For example, take the retention trial and change `<` to `<=` in the
control's DELETE. Keep January 8 as the cutoff. In both plans make three
copies of the trial with different seed dates for ID 2: January 7
(`before`), 8 (`boundary`) and 9 (`after`). In `before`, expect DELETE 2
and IDs `{3,4}` on the first pass, DELETE 0 and the same IDs on retry.
Keep the original expectations elsewhere. Only `boundary` catches the edit.
The report lists each trial using that file once, even if a lost row is
still missing on retry. It omits trials that don't use the file.

Check the inputs before attributing a difference to the edit. If the
cutoff comes from the clock, the two runs can straddle midnight. Even
the original SQL would then delete the event on the second run. Use the
same explicit instant in both versions and check the boundary row by ID.
Use unambiguous date literals. For example, `02/01/2040` falls on opposite
sides of January 15 under MDY and DMY. A seed check that counts rows will
miss this difference. Record the dates alongside the IDs.

A recorded failure despite matching the original checks is inconclusive,
not a successful assessment. Invalid evidence, incompatible plans and
other unsuccessful assessments exit 1. No assessment runs SQL.

### Replay on macOS

Compare the original files first. The export embeds the recorded SQL at
each step, without paths or file digests. Keep the original archive and
comparison. Use new filenames:

    ./pgworkbench report review --handoff received.json --input > replay.json
    cp replay.json independent.json

For an exact replay, run `replay.json`. To test your own rule, edit only
the relevant `expected` or `expected_rows` lines in `independent.json`.
Check both the first attempt and the retry. For example, if you require
ID 2 to survive, expect `"{2,3,4}"` after **both** deletes. Don't change
the seed, SQL or check query. Inspect the entire plan, including probes,
and verify your edit with `diff -u replay.json independent.json`.

The export is plain JSON with one field per line unless indentation would
exceed an input size limit. SQL line breaks stay escaped inside strings.

Replay needs a trusted scenario pack, unlike reading the report. With the
same macOS build unpacked alongside your review directory, run the following
from the review directory. Replace the first path with the directory that
contains both `pgworkbench` and `pgworkbench-pack.json`. Use a new `installed`
directory and put Bash 5 and the native PostgreSQL tools on PATH.

    package=/absolute/path/to/unpacked-build
    PGWORKBENCH_ROOT="$package" "$package/pgworkbench" pack init "$PWD/installed"
    PGWORKBENCH_ROOT="$PWD/installed" "$package/pgworkbench" review --handoff replay.json

For the independent run, use the same installed pack:

    PGWORKBENCH_ROOT="$PWD/installed" "$package/pgworkbench" review --handoff independent.json

No Go, Git or author workspace is required. With a trusted checkout instead,
use its root for `package` and its `generated/bin/pgworkbench` binary.

In the retention example, check the IDs after both deletes. With
`ts < date '2040-01-08'`, PostgreSQL reports `DELETE 1` then `DELETE 0`; both checks
return `{2,3,4}`. With `<=`, the first delete also removes ID 2. The retry
still says `DELETE 0`, but both checks now return `{3,4}`. Comparing that
failed handoff with the same inclusive SQL confirms a match and reports
`Recorded verdict: failed`. Comparing it with the original SQL rejects it.

Compare outcomes, not PIDs, timing or exact WAL values. Each replay has a
new batch ID. A passing fixture is not deployment approval.

### The fifth row

Suppose I give you this backfill and tell you I ran it twice.
It filled two labels and the retry returned `UPDATE 0`.

```sql
UPDATE contacts SET label=lower(raw) WHERE (raw IS NULL) <> (label IS NULL);
```

That was true of the first four rows in the [example](../examples/review/handoff.json).
I had a contact with no source and no label, and one with a source and a
manual label. I hadn't asked what happens to a manual label without a source.

The example now includes `(5, NULL, 'Manual')`. On that row the two sides
of `<>` are true and false. The first pass erases the label. The retry
still returns `UPDATE 0`.

Now leave the question in the plan alone: *Fill labels once, leaving existing
labels intact?* What happens if I change the expected answer?

In a fresh review directory with the binary and trusted pack from
[Replay on macOS](#replay-on-macos):

1. Copy the [example plan](../examples/review/handoff.json) to `approved.json`.
   Keep **only the backfill trial**, including all five rows. Put the SQL
   above in `migrations/backfill.sql` relative to the plan.
2. Copy `approved.json` to `author.json`. In this copy only, change
   `expected_rows` from 2 to 3 on Apply. In the expected values for Apply
   and Repeat, change `5=Manual` to `5=-` (the check displays NULL as a dash).
   Leave the seed and the retry count alone.
3. Run the author's plan:

```sh
PGWORKBENCH_ROOT="$PWD/installed" ./pgworkbench review --handoff author.json
```

Copy the file printed after `Handoff archive:` to `received.json`. Don't
use the archive from Quick Start. Compare it with the author's files:

```sh
./pgworkbench report review --handoff received.json --compare author.json
```

```text
Handoff: verified
Declarations and SQL: match
Recorded verdict: passed
The verdict uses the author's expectations. Check the observed values against your own rule.
```

Did we leave existing labels intact? Open the report and look at ID 5.

Both plans read the same SQL. Change only the plan you compare against:

```sh
./pgworkbench report review --handoff received.json --compare approved.json
```

The comparison exits 1. You don't need a copy of `author.json` to see
that the SQL stayed the same and three expectations changed:

```text
Handoff: verified
Comparison: mismatch
Recorded verdict: passed
Changed fields by position (recorded step names):
backfill step 2 "Apply": expected, expected_rows
backfill step 3 "Repeat": expected
```

Why give both plans the **new** SQL? Even swapping the order of
`raw IS NOT NULL` and `label IS NULL` in the original migration changes
the SQL bytes. The result is still two rows, then zero. Keeping the new
SQL fixed isolates the effect of changing the test.

To check the previous expectations against the recorded data, run
`./pgworkbench report review --handoff received.json --assess approved.json`.
It reports the lost label twice and the extra write on Apply. For a fresh
observation, inspect the SQL and run:

    PGWORKBENCH_ROOT="$PWD/installed" ./pgworkbench review --handoff approved.json

On these five rows the result is `failed`: the same `UPDATE 3` and `UPDATE 0`,
but now the report shows where `Manual` disappeared. If you only replay the
author's input, you repeat the author's expectations too.

One more question. How do you know that `5=-` means NULL?

I chose the dash when I wrote the check. If somebody actually typed a
dash as a label, my check would give you exactly the same answer. For
arbitrary text, keep the distinction in the result. For example:

```sql
SELECT json_agg(json_build_array(id, label) ORDER BY id)::text FROM contacts
```

Now `[5, null]` and `[5, "-"]` are different. If you switch to this check,
write the expected arrays for the seed, the change and the retry.

### Right row count, wrong people

Keep just the five-row backfill trial. Try this in `migrations/backfill.sql`:

```sql
UPDATE contacts AS d SET label = lower(s.raw)
FROM contacts AS s
WHERE d.raw IS NOT NULL AND d.label IS NULL AND s.id = 3 - d.id;
```

Ada gets Lin's label and Lin gets Ada's. Both versions write two rows,
then zero. Even the sorted list of labels is identical. The check catches
the swap because it keeps each label next to its ID.

Now replace `1=ada,2=lin` with `1=lin,2=ada` in the expected values for
Apply and Repeat. Leave the check, seed and row counts alone.

| SQL | Original expectations | Swapped expectations |
| --- | --- | --- |
| Original | passed | failed |
| Swapped | failed | passed |

Compare the last run against the original plan and SQL with `--compare`.
It flags both changes. Put the submitted SQL beside a copy of the original
plan. Now you can [assess the recorded values](#can-the-test-catch-a-mistake)
or rerun the plan for fresh observations.

### Independent author exercise

Copy the plan and its migrations directory. Keep only the retention trial,
adapt the cutoff, fixture, SQL and expected IDs to a new synthetic case.
Try an inclusive boundary as a negative control, then restore strict
comparison. Can a reviewer identify the missing row from the report alone?

In a separate copy of the full plan, change the backfill predicate to
`WHERE label IS NULL`. ID 4 has no source, so PostgreSQL writes a NULL
over a NULL. The values still match,
but the command tags are `UPDATE 3` and `UPDATE 1`. Try
`WHERE label IS DISTINCT FROM lower(raw)` instead: the retry affects zero
rows, but the first pass overwrites Custom and erases Manual on ID 5.
Both should yield a complete failed handoff. Record setup minutes, steps
requiring help, questions for the author and mistaken conclusions.
Keep that feedback separate from automated replay results.

## Standalone reviews

For one local scenario without a handoff, run either command from the
checkout after `make pgworkbench`:

    generated/bin/pgworkbench review examples/review/retention.json
    generated/bin/pgworkbench review examples/review/backfill.json

Keep review.tar.gz and report.md before removing disposable workspaces.
A standalone archive includes logs, local paths and run metadata. Inspect
it before sharing. Prefer a handoff for a pull request.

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
`WHERE raw IS NOT NULL AND label IS NULL` to `WHERE id < 3` in migrations/backfill.sql.
Use this mutation only with backfill-rows.json. The contention trial in the
full plan needs a single-row UPDATE and would stop before observing a lock.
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
counted-statement restrictions above. Both must finish with `UPDATE 1`.
A conditional probe that waits and then updates zero rows after rechecking
its predicate is outside this protocol; the observation is unavailable.
The holder runs the migration once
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

## Measure the change and its retry

    generated/bin/pgworkbench review examples/review/backfill-cost.json
    generated/bin/pgworkbench review examples/review/purge-cost.json

Set `"measure_cost": true` next to `expected_rows` on a plain UPDATE or
DELETE. Give the retry its own named step pointing at the same file.
Each step executes once. No implicit retry, EXPLAIN ANALYZE or warm-up.
Use a separate review for lock probes: their deliberate hold would change
the measurement. Setup and the fresh-session check are outside both windows.

- **Elapsed (ns)** is the difference between monotonic client offsets
  `sent_ns` and `received_ns` around one psql request and completion tag
  on an already connected, autocommitting writer. It includes client
  overhead, commit and any lock wait. There is no separate wait measurement.
- **WAL (bytes)** is the distance between two `pg_current_wal_insert_lsn()`
  positions on the isolated cluster. A separate observer samples before
  dispatch and after a read-only synchronization round trip. The window
  includes WAL from background work and any other sessions. Endpoint counts
  from pg_stat_activity (active sessions excluding writer and observer)
  cannot exclude activity between samples. This is neither physical disk
  traffic nor WAL attributable to one statement. Do not project these small
  fixture measurements onto production.

Inspect `artifacts/review.json` → `costs` by step name. Verification
recomputes both differences and checks session IDs, SQL digest, command
tag, cluster identity, timeline, server version, start and pg_stat_wal
reset time. The reset timestamp is a continuity check, not the source of
the byte count. Equal valid LSNs mean zero bytes. Missing or incompatible
endpoints, backwards movement, a reset, unavailable pg_stat_wal (requires
PostgreSQL 14+) or timeout (25 s per measurement, 15 s per statement)
prevent a verified cost. Inspect stdout.log; do not assume the DML failed
just because the closing sample failed.

No cost threshold is implied. A measured step can still fail its row
or state expectation. Older reviews without the flag have no cost result.
`--compare` checks the declaration; `--input` preserves it for a fresh
measurement, not an expectation that elapsed or WAL will be identical.

## Read and repeat a standalone review

This applies only to a standalone `review.tar.gz`, not a private trial
from a handoff. With a trusted binary of the same build, from a new
directory containing that archive:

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
