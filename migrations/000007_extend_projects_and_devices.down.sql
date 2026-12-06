ALTER MATERIALIZED VIEW telemetry_hourly SET (timescaledb.materialized_only = true);
ALTER MATERIALIZED VIEW telemetry_5min SET (timescaledb.materialized_only = true);

ALTER TABLE devices DROP CONSTRAINT IF EXISTS devices_api_key_hash_key;

ALTER TABLE tariff_schemes DROP COLUMN IF EXISTS version;

ALTER TABLE projects
    DROP CONSTRAINT IF EXISTS projects_daily_load_kwh_check,
    DROP CONSTRAINT IF EXISTS projects_location_pair_check,
    DROP CONSTRAINT IF EXISTS projects_longitude_check,
    DROP CONSTRAINT IF EXISTS projects_latitude_check,
    DROP CONSTRAINT IF EXISTS projects_site_type_check,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS daily_load_kwh,
    DROP COLUMN IF EXISTS longitude,
    DROP COLUMN IF EXISTS latitude,
    DROP COLUMN IF EXISTS site_type;

ALTER TABLE projects ALTER COLUMN user_id TYPE INT;
