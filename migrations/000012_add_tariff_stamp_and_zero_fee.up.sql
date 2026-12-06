-- Two more parts of an official bill:
-- stamp_per_kwh: a duty added to every kWh on top of the energy rate
--   (EgyptERA's consumption stamp, 3 pt/kWh for non-residential consumers).
-- zero_month_fee: what a month with zero consumption costs instead of the
--   first group's fee (EgyptERA's "zero and closed" fee). NULL = no such fee.
ALTER TABLE tariff_schemes
    ADD COLUMN stamp_per_kwh NUMERIC(10, 4) NOT NULL DEFAULT 0 CHECK (stamp_per_kwh >= 0),
    ADD COLUMN zero_month_fee NUMERIC(10, 2) CHECK (zero_month_fee >= 0);
