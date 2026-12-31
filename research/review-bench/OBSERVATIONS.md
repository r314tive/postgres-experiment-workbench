# Who read part1?

A Gather launched two workers. Beneath it, one of the scans of a Parallel
Append returned 320 rows in a single loop. Its worker list is empty.
Did a worker run that scan?

**Sometimes.** In two native runs on macOS arm64 with PostgreSQL 17.7,
the complete [JSON](parallel-append/plan.json) was identical, including
the order of the children. The second member was read by a worker in the
[first run](parallel-append/w1.csv) and by the leader in the
[second](parallel-append/w2.csv). No deterministic reader of that file
and node path can give a correct yes or no for both executions.

## Check the example

From a source checkout, using Python 3.9+ (standard library):

    python3 -IB research/review-bench/observations.py research/review-bench/parallel-append/manifest.json --expect-sha256 4d3934dd4b0c760063b888f74839bad15a63e9545890be3c73c9af959a2a9600
    python3 -IB -m unittest discover -s research/review-bench -p test_observations.py

The test walks down the plan and checks all 320 keys in each trace against
the claimed role. The manifest contains saved answers. To ask your own
build, with no server running:

    make pgworkbench
    generated/bin/pgworkbench report query --explain research/review-bench/parallel-append/plan.json --node 1.1.1.1.2

In an unpacked build, use `./pgworkbench` instead and skip the build step.

Expect `Executed: yes` and `Worker executed this node: unknown`. Rules that
always say yes on launch or no on an empty list each fail once. These are
two deliberately weak controls, not estimates of competing tools' quality.

## Distinguishing the executions

Both runs used the same [setup](parallel-append/setup.sql) and
[query](parallel-append/query.sql) on two fresh, isolated servers with
`log_line_prefix = '%p|%P|'` and `log_min_messages = log`. The table scans
aren't parallel-aware. PostgreSQL can assign each entire member of the
Append to a different process. Leader participation was on, forced
parallelism off. The leader PID came from the same session immediately
before EXPLAIN. For each row the filter logged a relation tag and key.
A worker line names the leader in the second field; the leader has an
empty second field. The check covered every key exactly once per relation.
The CSV files retain just the keys and roles for part1, sorted by key.
They are extracts, not authenticated server logs.

A marker proves row processing. Missing markers alone cannot rule out a
worker: a scan can execute and find no rows. Here every key was observed
in one process, and this non-partial scan had one loop in total.
An additional counted loop, even an empty one, would have raised that
total. This says nothing about initialization or I/O.

The files let you recheck this argument. Executing the SQL in a new
disposable cluster may produce another assignment or a different plan.
Using VERBOSE can expose worker loops in a **new** execution. It cannot
recover the schedule of either old one. The example is not a frequency
estimate, a timing test, or a claim that every blank worker list is ambiguous.

## Score another set

The last arm of the [manifest](parallel-append/manifest.json) is the
candidate. One run names exact plan and trace bytes, a unique ID and a
decision from each arm per target. Use one fixed question. Pin the
manifest separately to detect a missing run. Each execution needs its
own evidence including a run identifier if the trace would otherwise
repeat. The scorer checks bytes, node paths and a common target set for
identical plans. It does not interpret arbitrary traces or establish
whether their labels are true. Review those independently.

Count each (plan bytes, node path) once. A deterministic arm must return
the same answer on every occurrence. Opposing known observations prove
a collision: `unknown` is necessary, any definite answer is false
certainty. With just one observed label, agreement is empirical and an
abstention is not known to be necessary. Ignore unresolved observations
when assigning a label; report their count. A group with no known label
is unscored. Coverage gains and losses count changes between an abstention
and a matching answer only. Always read wrong answers and false certainty
alongside them. Distinct inputs need not be statistically independent.
