-- projects.user_id must match users.id (bigserial = BIGINT).
ALTER TABLE projects ALTER COLUMN user_id TYPE BIGINT;

-- Details collected during onboarding.
ALTER TABLE projects
    ADD COLUMN site_type      VARCHAR(20) NOT NULL DEFAULT 'residential',
    ADD COLUMN latitude       DOUBLE PRECISION,
    ADD COLUMN longitude      DOUBLE PRECISION,
    ADD COLUMN daily_load_kwh NUMERIC(10, 3),
    -- Optimistic locking: an UPDATE only succeeds if version is unchanged.
    ADD COLUMN version        INT NOT NULL DEFAULT 1,
    ADD CONSTRAINT projects_site_type_check CHECK (site_type IN ('residential', 'farm')),
    ADD CONSTRAINT projects_latitude_check  CHECK (latitude BETWEEN -90 AND 90),
    ADD CONSTRAINT projects_longitude_check CHECK (longitude BETWEEN -180 AND 180),
    ADD CONSTRAINT projects_location_pair_check CHECK ((latitude IS NULL) = (longitude IS NULL)),
    ADD CONSTRAINT projects_daily_load_kwh_check CHECK (daily_load_kwh >= 0);

ALTER TABLE tariff_schemes ADD COLUMN version INT NOT NULL DEFAULT 1;

-- Devices are looked up by key hash on every telemetry upload.
ALTER TABLE devices ADD CONSTRAINT devices_api_key_hash_key UNIQUE (api_key_hash);

-- Let chart queries include readings that are not yet materialized
-- (real-time aggregation); otherwise today's chart lags behind.
ALTER MATERIALIZED VIEW telemetry_5min SET (timescaledb.materialized_only = false);
ALTER MATERIALIZED VIEW telemetry_hourly SET (timescaledb.materialized_only = false);
