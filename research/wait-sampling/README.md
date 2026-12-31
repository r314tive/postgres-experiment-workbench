# How many waits are in 17 Lock samples?

A sampler checked one Postgres backend every 20 ms and recorded
`Lock:transactionid` 17 times in a row. Did it wait once?

Two writers updated the same row. Three different schedules produced
the same 17 answers, each ten times in the saved trace.

| Waiting requests | Lock samples | Requests missed entirely | Mean time reporting Lock |
| ---: | ---: | ---: | ---: |
| 1 | 17 | 0 | 340.08 ms |
| 17 | 17 | 0 | 238.58 ms |
| 33 | 17 | 16 | 198.84 ms |

In the last case, samples caught requests 1, 3, 5, …, 33. Every even-numbered
request started and finished between two reads. There are 16 gaps between
the first and last of 17 samples. Multiplying 17 by 20 ms estimates time
by assigning one sampling period to each hit.

## Check the observations without a server

From a checkout, Python 3.9+ with just the standard library is enough.
On Windows, use `py` in place of `python3`.

```sh
git clone --depth 1 https://github.com/r314tive/postgres-experiment-workbench.git
cd postgres-experiment-workbench
python3 -IB research/wait-sampling/report.py
```

This [reader](report.py) matches the saved reads to individual wait
intervals. It also checks a control where the writers updated **different**
rows. You can [inspect the data](recorded.jsonl) or run the tests.

```sh
python3 -IB -m unittest discover -s research/wait-sampling
```

## Try it on stock PostgreSQL

From that same directory, as a non-root user on Linux or macOS, with
[Go](../../.go-version), Make, Bash 5, Python 3.9+, PostgreSQL 14+ server
tools and libpq installed, run

```sh
make try-wait-sampling
```

Use a checkout without spaces. If you have more than one installation,
choose the server with `PGWORKBENCH_NATIVE_BINDIR=/path/to/bin make try-wait-sampling`.
Put the matching `pg_config` on PATH. The runner uses a private copy of
the Workbench pack, a new loopback cluster and the
[locks fixture](../../profiles/locks/sql/00_setup.sql). It ignores your
database connection settings. Do not point it at application data.

The last table in the PostgreSQL 18.7 run looked like this.

```text
case      attempts    17 in a row    Lock reads    XIDs seen
long             1          5/5             17    1
pulse17         17          5/5             17    17
pulse33         33          5/5             17    17
free            17          0/5              0    0
```

The first writer records its transaction IDs. The observer joins
`pg_stat_activity` to pending transaction ID locks in `pg_locks` for the
second writer. The two views can disagree around a transition. The report
counts those disagreements. Seeing 17 distinct XIDs rules out one
unchanged blocker here. It cannot establish whether the writer waited
another 16 times. **Attempts** counts scheduled pairs of updates.

Each row summarizes five repetitions in shuffled order. The middle column
counts runs with the exact 17 positive reads bracketed by two negative
ones. A different schedule on your machine is useful. Keep the actual
answers and check skipped slots. Passing Workbench checks means the
workload and its checks completed. A particular timing pattern is never
required to pass.

Now move the sample from +10 ms to the start of each 20 ms window.
The `pulse17` writer still tries at +3 ms and the holder still aims to
commit at +17 ms. How many waits can you see now?

```sh
python3 -IB research/wait-sampling/run.py --phase-ms 0
```

Try any whole number from 0 to 19. The [writer schedules](measure.py)
and the order of the trials stay the same. Each invocation gets its
own workspace.

<details>
<summary>What happened at +0 ms in the recorded run?</summary>

The sampler recorded zero Lock reads for `pulse17` five times in a row,
with no skipped slots. At +10 ms it recorded 17 each time. The sampler ran just as often.
With the earlier phase it kept looking in the gaps.

</details>

## Where did the other waits go?

The test shuffled ten different hold times from 0.35 to 40 ms, with gaps from
2.8 to 22.8 ms. Each of the two seeds gives 12 trials of 100 updates
with a random starting phase. Only the internal trace identifies which positive samples
belong to the same waiting request.

| Run | Seen at least once | Positive samples | Samples × 20 ms | Trace, rounded |
| --- | ---: | ---: | ---: | ---: |
| A | 621 / 1,200 | 770 | 15.400 s | 15.430 s |
| B | 624 / 1,200 | 773 | 15.460 s | 15.430 s |

The sampler missed **1,155 of 2,400 waits** altogether. They accounted for
about 4.57 seconds. Both totals came to **30.86 seconds**. The two errors
of about 30 ms happened to cancel. A different mixture of hold times and
gaps can change both results. Even with the same seeds, a fresh run missed
1,153 waits and estimated 30.900 s against about 30.845 s in the trace.
The constructed cases above say nothing about the frequency of one long
wait in production.

## Repeat the instrumented study on Linux

This optional path builds a separate PostgreSQL 18.7 in the workspace.
It requires a C toolchain, Make, Perl, Bison, Flex, patch, tar and bzip2
in addition to the checkout tools. It needs no system PostgreSQL service.
Read the [test-only patch](trace/postgres-18.7.patch),
[backend module](trace/waitlab.c) and [build steps](trace/build.sh)
before running. Allow several minutes and a few GiB of free space.
Use a fresh download destination.

```sh
make pgworkbench
mkdir -p generated
curl -fL https://ftp.postgresql.org/pub/source/v18.7/postgresql-18.7.tar.bz2 -o generated/postgresql-18.7.tar.bz2
python3 -IB research/wait-sampling/run.py --trace generated/postgresql-18.7.tar.bz2
```

[run.py](run.py) checks the source SHA-256 before extraction and applies
the patch only in a new private build. Never install this module in an
existing server. The five runs use fresh clusters. They cover the grid,
both random-gap seeds and two separate cost comparisons.

One waiting request means one entry to `ProcSleep` on the second writer.
It may wake and report Lock again within that request. Timestamps on
both sides of each status change in `WaitEventSetWait` bound the time
reporting Lock. The observer timestamps the actual read of
`wait_event_info` inside Postgres using the same Linux monotonic clock.
The SQL query itself reads only `pg_stat_activity` in this version. The
measurement covers reported status, not CPU scheduling or end-to-end query latency.

### What did the measurement change?

In a separate test, each writer commits 12,000 single-row increments
without deliberate pauses. Each block shuffles four modes. Sampling is
always on. The extra marks are on the writer, the observer, both or
neither. The report compares both with neither within each block.
Formatting the buffers happens after the timed part. Both modes use
the same patched binary.

The first 16 blocks gave **+13.03%** elapsed time. The 48-block repeat
gave **+0.15%**. The initial slowdown did not recur. The report
uses the geometric mean of paired time ratios, excludes warm-up and
resamples whole blocks 10,000 times for descriptive 95% intervals.
This comparison does not price the inactive patch or writing logs to disk.

## Inspect or share a run

The [runner](run.py) prints a new workspace under `generated/`. Each run
has a plan, `report.md`, `run.tar.gz`, a separate `observations.jsonl`
and a stopped cluster under `pack/`. To recount, replace the path with
the printed workspace.

```sh
python3 -IB research/wait-sampling/report.py generated/wait-sampling.XXXXXXXX
```

The CLI verifies each run and bundle. The reader also checks the SHA-256
of the observations against the receipt in the bundled workload log.
On a received bundle, verify it independently with a trusted CLI of the
same build using `pgworkbench run verify --archive path/to/run.tar.gz`.
Inspect files for local details before sharing. Keep the private workspace
and its database local. To compare machines, start with the last table,
the PostgreSQL version and the number of skipped slots.

The checked-in file is a reduced extract of the original Workbench runs
on PostgreSQL 18.7, Linux x86-64 under WHPX, `synchronous_commit=off`.
It keeps the four grid cases, the gap trials and elapsed times including
warm-ups. It omits process IDs, absolute timestamps, paths and unrelated
controls. The grid was renumbered after those controls were removed.
This is a replayable observation set, not an authenticated run archive.

- Each line is a trial or block. Times are integer nanoseconds relative
  to a trial origin, or elapsed nanoseconds for the cost blocks.
- A traced sample holds slot, time before and after the read, and raw
  wait word. A wait holds request ID, wait word, then two timestamps
  around the start and two around the end.
- Stock samples instead hold slot, client send and receive times,
  a Lock flag and a possibly empty XID. Slot 0 and the final slot
  are controls. The reader never invents reads for missed timer ticks.
- Cost modes `sample`, `marked`, `both` and `all` mean polling alone,
  polling with read marks, polling with writer marks, and polling with
  both sets of marks. Block 0 is warm-up.
