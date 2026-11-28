DROP TABLE IF EXISTS auth_sessions;

DROP INDEX IF EXISTS idx_subscriptions_expiry;
DROP INDEX IF EXISTS idx_devices_node_active;
DROP INDEX IF EXISTS idx_nodes_country_status;

ALTER TABLE offerings
    DROP CONSTRAINT IF EXISTS offerings_traffic_limit_bytes_check;
ALTER TABLE offerings
    DROP COLUMN IF EXISTS traffic_limit_bytes;

ALTER TABLE subscriptions
    DROP CONSTRAINT IF EXISTS subscriptions_traffic_limit_bytes_check;
ALTER TABLE subscriptions
    DROP COLUMN IF EXISTS traffic_limit_bytes;

ALTER TABLE devices
    DROP COLUMN IF EXISTS enabled,
    DROP COLUMN IF EXISTS updated_at;

ALTER TABLE nodes
    DROP COLUMN IF EXISTS country_code;
