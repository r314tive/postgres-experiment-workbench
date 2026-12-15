\set ON_ERROR_STOP on
\pset null '[null]'

SELECT current_setting('server_version_num')::integer >= 170000 AS wal_pg17,
       current_setting('server_version_num')::integer >= 180000 AS wal_pg18
\gset

\echo 'diagnostic: wal (pg_stat_wal)'

SELECT
  clock_timestamp() AS sampled_at,
  CASE WHEN NOT pg_is_in_recovery() THEN pg_current_wal_lsn() END AS current_wal_lsn,
  wal_records,
  wal_fpi,
  pg_size_pretty(wal_bytes) AS wal_bytes,
  wal_buffers_full,
  stats_reset
FROM pg_catalog.pg_stat_wal;

\if :wal_pg18
\echo 'diagnostic: WAL I/O (pg_stat_io)'
SELECT backend_type, context, writes, fsyncs, stats_reset
FROM pg_catalog.pg_stat_io
WHERE object = 'wal'
ORDER BY backend_type, context;
\else
\echo 'diagnostic: WAL I/O (pg_stat_wal)'
SELECT wal_write, wal_sync, stats_reset
FROM pg_catalog.pg_stat_wal;
\endif

\if :wal_pg17
\echo 'diagnostic: checkpoints (pg_stat_checkpointer)'
SELECT
  num_timed,
  num_requested,
\if :wal_pg18
  num_done,
  slru_written,
\endif
  restartpoints_timed,
  restartpoints_req,
  restartpoints_done,
  write_time,
  sync_time,
  buffers_written,
  stats_reset
FROM pg_catalog.pg_stat_checkpointer;

\echo 'diagnostic: background writer (pg_stat_bgwriter)'
SELECT buffers_clean, maxwritten_clean, buffers_alloc, stats_reset
FROM pg_catalog.pg_stat_bgwriter;
\else
\echo 'diagnostic: checkpoints and background writer (pg_stat_bgwriter)'
SELECT
  checkpoints_timed,
  checkpoints_req,
  checkpoint_write_time,
  checkpoint_sync_time,
  buffers_checkpoint,
  buffers_clean,
  maxwritten_clean,
  buffers_backend,
  buffers_backend_fsync,
  buffers_alloc,
  stats_reset
FROM pg_catalog.pg_stat_bgwriter;
\endif

\unset wal_pg17
\unset wal_pg18
