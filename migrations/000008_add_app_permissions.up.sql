INSERT INTO permissions (code)
SELECT code FROM (VALUES
    ('edocs:read'),
    ('edocs:write'),
    ('tariffs:write'),
    ('metrics:read')
) AS new_permissions(code)
WHERE NOT EXISTS (SELECT 1 FROM permissions p WHERE p.code = new_permissions.code);

-- Every user could read energy documents before this permission existed;
-- keep it that way for accounts created before this migration.
INSERT INTO user_permissions (user_id, permission_id)
SELECT u.id, p.id
FROM users u CROSS JOIN permissions p
WHERE p.code = 'edocs:read'
ON CONFLICT DO NOTHING;
