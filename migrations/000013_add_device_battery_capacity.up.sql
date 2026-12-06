-- The battery's usable capacity as the inverter reports it in its readings
-- (battery_capacity_kwh). Kept on the device, not per reading: it changes
-- only when the battery bank does, and raw readings expire after 30 days.
ALTER TABLE devices
    ADD COLUMN battery_capacity_kwh REAL CHECK (battery_capacity_kwh > 0),
    ADD COLUMN battery_capacity_reported_at TIMESTAMPTZ;
