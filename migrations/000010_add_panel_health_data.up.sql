-- Data from the monitoring board fitted to the inverter, for the panel
-- health check. Columns on a compressed hypertable are added one at a time
-- and without constraints; the API validates the values.
ALTER TABLE telemetry_logs ADD COLUMN panel_temp_c REAL;   -- back-of-panel temperature, °C
ALTER TABLE telemetry_logs ADD COLUMN irradiance_wm2 REAL; -- sunlight on the panel plane, W/m²

-- DC voltage and current of each panel string, as measured by the board.
CREATE TABLE string_readings (
    device_id    INT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    recorded_at  TIMESTAMPTZ NOT NULL,
    string_index SMALLINT NOT NULL CHECK (string_index BETWEEN 1 AND 24),
    voltage_v    REAL NOT NULL,
    current_a    REAL NOT NULL,
    PRIMARY KEY (device_id, recorded_at, string_index)
);

SELECT create_hypertable('string_readings', 'recorded_at', chunk_time_interval => INTERVAL '1 day');

ALTER TABLE string_readings SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'device_id, string_index',
    timescaledb.compress_orderby   = 'recorded_at DESC'
);
SELECT add_compression_policy('string_readings', INTERVAL '3 days');
-- Same raw retention as telemetry_logs.
SELECT add_retention_policy('string_readings', INTERVAL '30 days');
