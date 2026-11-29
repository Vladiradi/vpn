-- Never let the admin deletion below cascade into VPN resources. MigratePanel performs
-- the same preflight before writing the admin database; this is the final SQL guard.
DO $$
DECLARE
    admin_devices BIGINT;
    admin_subscriptions BIGINT;
    admin_legacy_subscriptions BIGINT;
BEGIN
    SELECT
        (SELECT COUNT(*) FROM devices WHERE user_id IN (SELECT id FROM users WHERE role = 'admin')),
        (SELECT COUNT(*) FROM subscriptions WHERE user_id IN (SELECT id FROM users WHERE role = 'admin')),
        (SELECT COUNT(*) FROM legacy_subscriptions WHERE user_id IN (SELECT id FROM users WHERE role = 'admin'))
    INTO admin_devices, admin_subscriptions, admin_legacy_subscriptions;

    IF admin_devices > 0 OR admin_subscriptions > 0 OR admin_legacy_subscriptions > 0 THEN
        RAISE EXCEPTION 'cannot split admin identity: legacy admins own VPN resources (devices=%, current subscriptions=%, legacy subscriptions=%); reassign or remove these resources before migration',
            admin_devices, admin_subscriptions, admin_legacy_subscriptions;
    END IF;
END
$$;

-- MigratePanel copies these rows to the admin database before applying this migration.
DELETE FROM auth_sessions
WHERE user_id IN (SELECT id FROM users WHERE role = 'admin');

DELETE FROM audit_log
WHERE actor_id IN (SELECT id FROM users WHERE role = 'admin');

DELETE FROM users WHERE role = 'admin';

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users
    ADD CONSTRAINT users_role_check CHECK (role = 'user');
