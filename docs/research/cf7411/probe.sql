SET timezone='UTC';
SET datestyle='ISO,YMD';
SET lc_time='C';
SELECT version(),current_setting('TimeZone'),current_setting('DateStyle'),current_setting('lc_time');
CREATE TEMP TABLE cases AS
WITH src AS (
 SELECT (4*(ord-1)+2*d+s)::int id,
 timestamp '2024-01-01'+2*d*interval '1 day'+(s-1)*interval '1 second' ts, mask
 FROM unnest(ARRAY['YYYYDDD DAY-SSSSS','YYYYDDD DAY"-"SSSSS','YYYYDDD DAY -SSSSS','YYYYDDD DAY "-"SSSSS','YYYYDDD FMDAY"-"SSSSS','YYYYDDD DAY"/"SSSSS']) WITH ORDINALITY AS m(mask,ord)
 CROSS JOIN generate_series(0,1) d CROSS JOIN generate_series(1,2) s
)
SELECT *,to_char(ts,mask) rendered,NULL::text result FROM src;
\copy (select id,ts,mask,rendered from cases order by id) to 'inputs.csv' csv header
CREATE FUNCTION pg_temp.probe(t timestamp,m text,v text) RETURNS text LANGUAGE plpgsql AS $$
DECLARE actual timestamptz;
BEGIN
 actual := to_timestamp(v,m);
 RETURN CASE WHEN actual IS NULL THEN 'null' WHEN actual=t AT TIME ZONE 'UTC' THEN 'ok' ELSE 'wrong' END;
EXCEPTION WHEN SQLSTATE '22007' OR SQLSTATE '22008' THEN RETURN SQLSTATE;
END $$;
UPDATE cases SET result=pg_temp.probe(ts,mask,rendered);
\copy (select id,result from cases order by id) to 'results.csv' csv header
