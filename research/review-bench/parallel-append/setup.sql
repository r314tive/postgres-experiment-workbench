CREATE FUNCTION observe(tag text, v integer) RETURNS integer
                 LANGUAGE plpgsql PARALLEL SAFE STABLE COST 100 AS $body$
              BEGIN
                RAISE LOG 'sample % %', tag, v;
                RETURN v;
              END
              $body$;
CREATE TABLE solo (i int) WITH (parallel_workers=0);
INSERT INTO solo SELECT generate_series(1,15);
ANALYZE solo;
CREATE TABLE part0 (i int) WITH (parallel_workers=0);
INSERT INTO part0 SELECT generate_series(1,320);
ANALYZE part0;
CREATE TABLE part1 (i int) WITH (parallel_workers=0);
INSERT INTO part1 SELECT generate_series(1,320);
ANALYZE part1;
CREATE TABLE part2 (i int) WITH (parallel_workers=0);
INSERT INTO part2 SELECT generate_series(1,320);
ANALYZE part2;
CREATE TABLE part3 (i int) WITH (parallel_workers=0);
INSERT INTO part3 SELECT generate_series(1,320);
ANALYZE part3;
CREATE TABLE part4 (i int) WITH (parallel_workers=0);
INSERT INTO part4 SELECT generate_series(1,320);
ANALYZE part4;
CREATE TABLE part5 (i int) WITH (parallel_workers=0);
INSERT INTO part5 SELECT generate_series(1,320);
ANALYZE part5;
CREATE TABLE outertab (i int) WITH (parallel_workers=2);
INSERT INTO outertab SELECT generate_series(1,960);
ANALYZE outertab;
CREATE TABLE dimension (i int PRIMARY KEY) WITH (parallel_workers=0);
INSERT INTO dimension SELECT generate_series(1,960);
ANALYZE dimension;
