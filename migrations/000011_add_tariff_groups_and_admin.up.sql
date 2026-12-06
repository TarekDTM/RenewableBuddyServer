-- Consumption groups: a scheme may price each month by the group its total
-- consumption falls in, as Egypt's official tariffs do. Each group covers a
-- range of the month's total kWh, has its own progressive bands starting at
-- 0 kWh, and a fixed monthly fee. A scheme without groups keeps using
-- tariff_tiers as one progressive set of bands.
CREATE TABLE tariff_groups (
    scheme_id   INT NOT NULL REFERENCES tariff_schemes(id) ON DELETE CASCADE,
    group_no    SMALLINT NOT NULL,
    from_kwh    NUMERIC(10, 2) NOT NULL,            -- exclusive, except 0 for the first group
    to_kwh      NUMERIC(10, 2),                     -- inclusive; NULL = no upper bound
    monthly_fee NUMERIC(10, 2) NOT NULL DEFAULT 0 CHECK (monthly_fee >= 0),
    PRIMARY KEY (scheme_id, group_no),
    CHECK (to_kwh IS NULL OR to_kwh > from_kwh)
);

CREATE TABLE tariff_group_tiers (
    scheme_id    INT NOT NULL,
    group_no     SMALLINT NOT NULL,
    tier_no      SMALLINT NOT NULL,
    from_kwh     NUMERIC(10, 2) NOT NULL,
    to_kwh       NUMERIC(10, 2),
    rate_per_kwh NUMERIC(10, 4) NOT NULL CHECK (rate_per_kwh >= 0),
    PRIMARY KEY (scheme_id, group_no, tier_no),
    FOREIGN KEY (scheme_id, group_no) REFERENCES tariff_groups(scheme_id, group_no) ON DELETE CASCADE,
    CHECK (to_kwh IS NULL OR to_kwh > from_kwh)
);

-- Where a scheme's rates come from, e.g. the regulator's page.
ALTER TABLE tariff_schemes ADD COLUMN source TEXT NOT NULL DEFAULT '';

-- Access to the admin API and dashboard.
INSERT INTO permissions (code)
SELECT 'admin:access'
WHERE NOT EXISTS (SELECT 1 FROM permissions WHERE code = 'admin:access');
