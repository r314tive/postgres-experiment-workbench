# Diagnostics

Diagnostics are read-only SQL snippets for quickly inspecting a local
PostgreSQL experiment target. They are not a replacement for profile-specific
assertions; they are small reusable DBA views into the current runtime state.

Run:

```bash
make diagnostics-list
make diagnostics-show DIAGNOSTIC=activity
make diagnostics-run DIAGNOSTIC=activity
```

Available diagnostics:

- `activity`: active sessions, wait events, transaction/query age, and query
  text preview.
- `locks`: blocking relationships from `pg_blocking_pids()` plus lock summary.
- `settings`: non-default or pending restart settings from `pg_settings`.
- `table_health`: live/dead tuple counters, vacuum/analyze counters, and table
  size.
- `index_health`: index scan counters, table write counters, index size, and a
  simple observation signal.
- `wal`: WAL and checkpoint counters.
- `replication`: replication sender and slot state.

The catalog draws on diagnostic categories from [Data Egret's pg-utils](https://github.com/dataegret/pg-utils).

## WAL and checkpoints

`make diagnostics-run DIAGNOSTIC=wal` and `make monitor` use the same psql
script. The server version determines which counters appear:

| PostgreSQL | WAL writes and syncs | Checkpoints |
|---|---|---|
| 15–16 | `pg_stat_wal.wal_write`, `wal_sync` | `pg_stat_bgwriter` |
| 17 | `pg_stat_wal.wal_write`, `wal_sync` | `pg_stat_checkpointer` |
| 18 | `pg_stat_io.writes`, `fsyncs` for `object = 'wal'`, by backend type and context | `pg_stat_checkpointer`, including `num_done` and `slru_written` |

These are cluster-wide counters. Compare samples only within the same
`stats_reset` period for each view. On PostgreSQL 18, `num_done` counts
completed checkpoints; timed and requested counts can include skipped ones.
On a standby, `current_wal_lsn` is `[null]`. Missing counters are not zeros.

To check both reports on an already running workbench `native` / `single`
cluster, set `POSTGRES_PORT` and `PGWORKBENCH_NATIVE_BINDIR` to match that
cluster, then run `./tests/diagnostics_live.sh`. It verifies the managed data
directory and executes both scripts in a read-only transaction.
