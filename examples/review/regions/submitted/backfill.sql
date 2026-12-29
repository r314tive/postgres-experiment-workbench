UPDATE tenant_site SET region = suggested
WHERE site = 7 AND region IS DISTINCT FROM suggested;
