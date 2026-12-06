DROP TABLE IF EXISTS solar_estimates;

ALTER TABLE projects
    DROP CONSTRAINT IF EXISTS projects_system_kwp_check,
    DROP COLUMN IF EXISTS system_kwp;
