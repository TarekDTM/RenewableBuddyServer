ALTER TABLE devices
    DROP COLUMN IF EXISTS battery_capacity_reported_at,
    DROP COLUMN IF EXISTS battery_capacity_kwh;
