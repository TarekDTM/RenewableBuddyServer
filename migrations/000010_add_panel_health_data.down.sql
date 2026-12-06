SELECT remove_compression_policy('string_readings', if_exists => TRUE);
SELECT remove_retention_policy('string_readings', if_exists => TRUE);
DROP TABLE IF EXISTS string_readings;

ALTER TABLE telemetry_logs DROP COLUMN IF EXISTS irradiance_wm2;
ALTER TABLE telemetry_logs DROP COLUMN IF EXISTS panel_temp_c;
