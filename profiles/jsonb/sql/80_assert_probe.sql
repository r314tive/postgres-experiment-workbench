\set ON_ERROR_STOP on

BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL client_min_messages = notice;

DO $$
DECLARE
    probe constant text := $probe$
        SELECT id FROM jsonb_lab.events
        WHERE doc @> '{"kind":"purchase","score":42}'::jsonb
    $probe$;
    report json;
    event_count bigint;
    expected_ids bigint[];
    actual_ids bigint[];
BEGIN
    EXECUTE 'EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) ' || probe INTO report;
    RAISE NOTICE 'jsonb-indexing validation plan: %', report;

    IF NOT jsonb_path_exists(report::jsonb,
        '$.** ? (@."Node Type" == "Bitmap Index Scan" &&
                 @."Index Name" == "events_doc_path_gin_idx" &&
                 @."Actual Loops" > 0 && @."Actual Rows" > 0)') THEN
        RAISE EXCEPTION 'jsonb-indexing: expected this probe to use events_doc_path_gin_idx';
    END IF;

    -- score 42 repeats every 1000 IDs; every third such ID is a purchase.
    SELECT count(*) INTO event_count FROM jsonb_lab.events;
    expected_ids := ARRAY(SELECT generate_series(42::bigint, event_count, 3000));
    EXECUTE 'SELECT array_agg(id ORDER BY id) FROM (' || probe || ') AS matches' INTO actual_ids;
    IF event_count NOT IN (15000, 100000, 500000)
       OR actual_ids IS DISTINCT FROM expected_ids
       OR (report #>> '{0,Plan,Actual Rows}')::numeric IS DISTINCT FROM cardinality(expected_ids) THEN
        RAISE EXCEPTION 'jsonb-indexing: unexpected purchase IDs, expected %, got %', expected_ids, actual_ids;
    END IF;
END
$$;
ROLLBACK;
