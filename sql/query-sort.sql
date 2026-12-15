SELECT count(*)
FROM (
    SELECT id
    FROM smoke.items
    ORDER BY payload, id
) AS ordered;
