SET jit=off;
SET min_parallel_table_scan_size=0;
SET parallel_setup_cost=0;
SET parallel_tuple_cost=0;
SET enable_parallel_append=on;
SET max_parallel_workers=2;
SET max_parallel_workers_per_gather=2;
SET parallel_leader_participation=on;
SET debug_parallel_query=off;
SET client_min_messages=warning;
SELECT pg_backend_pid();
EXPLAIN (ANALYZE, VERBOSE FALSE, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF, FORMAT JSON)
SELECT sum(i) FROM (SELECT i FROM part0 WHERE observe('part0', i)>0 UNION ALL SELECT i FROM part1 WHERE observe('part1', i)>0 UNION ALL SELECT i FROM part2 WHERE observe('part2', i)>0 UNION ALL SELECT i FROM part3 WHERE observe('part3', i)>0 UNION ALL SELECT i FROM part4 WHERE observe('part4', i)>0 UNION ALL SELECT i FROM part5 WHERE observe('part5', i)>0) q;
