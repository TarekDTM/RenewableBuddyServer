-- Gives an existing, activated account full admin rights: admin:access
-- (the admin dashboard) plus tariffs:write, edocs:read, edocs:write and
-- metrics:read. Run with psql -v email=someone@example.com (see make admin).
\set ON_ERROR_STOP on

SELECT CASE WHEN EXISTS (SELECT 1 FROM users WHERE email = :'email')
       THEN 'granting admin rights to ' || :'email'
       ELSE 'no account with that email: sign up first' END AS result;

INSERT INTO user_permissions (user_id, permission_id)
SELECT u.id, p.id
FROM users u CROSS JOIN permissions p
WHERE u.email = :'email'
  AND p.code IN ('admin:access', 'tariffs:write', 'edocs:read', 'edocs:write', 'metrics:read')
ON CONFLICT DO NOTHING;

UPDATE users SET activated = true WHERE email = :'email' AND NOT activated;
