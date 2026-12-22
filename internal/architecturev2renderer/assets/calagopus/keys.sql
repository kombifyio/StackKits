\set setup_raw `cat "$STACKKIT_APPLICATION_API_KEY_FILE"`
\set client_raw `cat "$STACKKIT_CLIENT_API_KEY_FILE"`
SELECT 1 / count(*) FROM users WHERE lower(email) = lower(:'email');
INSERT INTO user_api_keys (user_uuid, name, key_start, key, user_permissions, admin_permissions, server_permissions)
SELECT u.uuid, k.name, substr(k.key, 1, 16), encode(sha256(convert_to(k.key, 'UTF8')), 'hex'), k.user_permissions, k.admin_permissions, k.server_permissions
FROM users u, (VALUES
  ('stackkit-setup', 'c7sp_' || :'setup_raw', ARRAY['servers.read']::varchar[],
   ARRAY['settings.read', 'settings.update', 'users.read', 'locations.create', 'locations.read', 'nodes.create', 'nodes.read',
         'nodes.update', 'nodes.reset-token', 'nodes.allocations', 'nests.create', 'nests.read', 'eggs.create', 'eggs.read',
         'eggs.update', 'servers.create', 'servers.read', 'servers.update', 'servers.variables']::varchar[],
   ARRAY['control.read-console', 'control.console', 'control.start', 'control.stop', 'control.restart', 'files.create',
         'files.read', 'files.read-content', 'files.update', 'startup.read', 'startup.update', 'settings.install']::varchar[]),
  ('stackkit-owner-client', 'c7sp_' || :'client_raw', ARRAY['servers.read']::varchar[], ARRAY[]::varchar[],
   ARRAY['control.read-console', 'control.console', 'control.start', 'control.stop', 'control.restart', 'files.create',
         'files.read', 'files.read-content', 'files.update', 'startup.read']::varchar[])
) AS k(name, key, user_permissions, admin_permissions, server_permissions)
WHERE lower(u.email) = lower(:'email')
ON CONFLICT (user_uuid, name) DO UPDATE SET key_start = EXCLUDED.key_start, key = EXCLUDED.key,
  user_permissions = EXCLUDED.user_permissions, admin_permissions = EXCLUDED.admin_permissions,
  server_permissions = EXCLUDED.server_permissions, enabled = true, expires = NULL;
