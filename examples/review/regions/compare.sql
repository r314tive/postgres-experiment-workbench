\set ON_ERROR_STOP on
BEGIN;
CREATE TEMP TABLE tenant_site (tenant int, site int, region int, suggested int, PRIMARY KEY (tenant, site));
INSERT INTO tenant_site VALUES (101,7,88,5), (102,7,NULL,7), (102,2,5,9);
SELECT string_agg(tenant || '/' || site || '=' || coalesce(region::text, '-'), ',' ORDER BY tenant, site) FROM tenant_site;
SAVEPOINT seeded;

\echo submitted
\ir submitted/backfill.sql
SELECT string_agg(tenant || '/' || site || '=' || coalesce(region::text, '-'), ',' ORDER BY tenant, site) FROM tenant_site;
\ir submitted/backfill.sql
SELECT string_agg(tenant || '/' || site || '=' || coalesce(region::text, '-'), ',' ORDER BY tenant, site) FROM tenant_site;

ROLLBACK TO seeded;
\echo corrected
\ir corrected/backfill.sql
SELECT string_agg(tenant || '/' || site || '=' || coalesce(region::text, '-'), ',' ORDER BY tenant, site) FROM tenant_site;
\ir corrected/backfill.sql
SELECT string_agg(tenant || '/' || site || '=' || coalesce(region::text, '-'), ',' ORDER BY tenant, site) FROM tenant_site;
ROLLBACK;
