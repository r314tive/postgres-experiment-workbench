# jsonb

Generic JSONB behavior profile.

It creates a disposable event table with structured `jsonb` documents and then
exercises:

- containment predicates;
- GIN `jsonb_path_ops`;
- expression indexes on JSONB fields;
- partial indexes derived from JSONB fields;
- rolled-back `jsonb_set` updates.

Useful for testing tools that inspect JSONB-heavy schemas, preserve expression
indexes, compare query plans, dump/restore JSONB values, or validate metadata
around generated document shapes.

Run:

```bash
make profile-reset PROFILE=jsonb PROFILE_SIZE=small
make profile-run PROFILE=jsonb WORKLOAD_SQL=30_diagnostics.sql
make experiment-run EXPERIMENT_SPEC=jsonb-indexing
```

The broad containment examples may legitimately use sequential scans.
During validation, the experiment checks a selective containment query for
`{"kind":"purchase","score":42}` with the planner's normal choices.
The small dataset must return IDs 42, 3042, 6042, 9042 and 12042. The
executed plan must use `events_doc_path_gin_idx`, not just show the index
in the catalog. See `jsonb-indexing validation plan` in the run's
`stdout.log` for the full JSON plan. This proves index use for that probe,
not a speedup or a plan choice for other predicates.
