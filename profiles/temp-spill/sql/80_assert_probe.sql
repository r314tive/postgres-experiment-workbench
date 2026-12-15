\set ON_ERROR_STOP on

BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL work_mem = '64kB';
SET LOCAL client_min_messages = notice;

DO $$
DECLARE
    report json;
    item_count bigint;
BEGIN
    EXECUTE $probe$
        EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
        SELECT id, group_id, payload
        FROM temp_spill.items
        ORDER BY payload, id
    $probe$ INTO report;
    RAISE NOTICE 'temp-spill validation plan: %', report;

    -- A parallel sort can spill in a worker even if the leader does not.
    IF NOT EXISTS (
        SELECT 1
        FROM jsonb_path_query(report::jsonb, '$.** ? (@."Node Type" == "Sort")') AS s(node)
        WHERE (node->>'Actual Loops')::numeric > 0
          AND (node->>'Temp Written Blocks')::numeric > 0
          AND (node @? '$ ? (@."Sort Space Type" == "Disk" && @."Sort Space Used" > 0)'
            OR node @? '$.Workers[*] ? (@."Sort Space Type" == "Disk" && @."Sort Space Used" > 0)')
    ) THEN
        RAISE EXCEPTION 'temp-spill: expected this sort to spill to disk';
    END IF;

    SELECT count(*) INTO item_count FROM temp_spill.items;
    IF item_count NOT IN (50000, 200000, 1000000)
       OR (report #>> '{0,Plan,Actual Rows}')::numeric IS DISTINCT FROM item_count THEN
        RAISE EXCEPTION 'temp-spill: unexpected sort result size, table rows=%', item_count;
    END IF;
END
$$;
ROLLBACK;
