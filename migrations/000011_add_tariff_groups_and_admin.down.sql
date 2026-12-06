DELETE FROM permissions WHERE code = 'admin:access';
ALTER TABLE tariff_schemes DROP COLUMN IF EXISTS source;
DROP TABLE IF EXISTS tariff_group_tiers;
DROP TABLE IF EXISTS tariff_groups;
