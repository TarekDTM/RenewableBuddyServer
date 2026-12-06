-- user_permissions rows go with them (ON DELETE CASCADE).
DELETE FROM permissions
WHERE code IN ('edocs:read', 'edocs:write', 'tariffs:write', 'metrics:read');
