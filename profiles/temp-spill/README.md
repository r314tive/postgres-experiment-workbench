# temp-spill

Creates a bounded dataset for sort and hash aggregate spills, then runs low
`work_mem` probes that expose temporary file behavior through plans and
database counters.

Run:

```bash
make profile-reset PROFILE=temp-spill PROFILE_SIZE=small
make experiment-run EXPERIMENT_SPEC=temp-spill
```

The experiment repeats the ordered scan during validation at `work_mem=64kB`.
Look for `temp-spill validation plan` in the run's `stdout.log` for the
complete `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)` output. The scan must
return all rows, and an executed Sort must report temporary blocks written
and disk space used by the leader or a worker. The database-wide counters
and the separate aggregate example are diagnostic only. This check does not
measure spill latency.

Useful follow-up:

```bash
METRICS_DURATION=10 METRICS_INTERVAL=1 make metrics-sample
make monitor
```
