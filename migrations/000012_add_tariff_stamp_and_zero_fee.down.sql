ALTER TABLE tariff_schemes
    DROP COLUMN IF EXISTS zero_month_fee,
    DROP COLUMN IF EXISTS stamp_per_kwh;
