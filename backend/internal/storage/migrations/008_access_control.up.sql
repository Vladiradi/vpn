ALTER TABLE nodes
    ADD COLUMN IF NOT EXISTS country_code VARCHAR(2);
-- The previous MVP supported only Germany. New nodes must provide their country explicitly.
UPDATE nodes SET country_code = 'DE' WHERE country_code IS NULL;
ALTER TABLE nodes
    ALTER COLUMN country_code SET NOT NULL;

ALTER TABLE devices
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ADD COLUMN IF NOT EXISTS enabled BOOLEAN NOT NULL DEFAULT TRUE;

ALTER TABLE offerings
    ADD COLUMN IF NOT EXISTS traffic_limit_bytes BIGINT;
ALTER TABLE offerings
    DROP CONSTRAINT IF EXISTS offerings_traffic_limit_bytes_check;
ALTER TABLE offerings
    ADD CONSTRAINT offerings_traffic_limit_bytes_check
    CHECK (traffic_limit_bytes IS NULL OR traffic_limit_bytes > 0);

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS traffic_limit_bytes BIGINT;

ALTER TABLE subscriptions
    DROP CONSTRAINT IF EXISTS subscriptions_traffic_limit_bytes_check;
ALTER TABLE subscriptions
    ADD CONSTRAINT subscriptions_traffic_limit_bytes_check
    CHECK (traffic_limit_bytes IS NULL OR traffic_limit_bytes > 0);

CREATE TABLE IF NOT EXISTS auth_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    refresh_token_hash CHAR(64) UNIQUE NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_at TIMESTAMPTZ,
    replaced_by UUID
);

CREATE INDEX IF NOT EXISTS idx_nodes_country_status ON nodes(country_code, status);
CREATE INDEX IF NOT EXISTS idx_devices_node_active ON devices(node_id) WHERE revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_subscriptions_expiry ON subscriptions(status, expires_at);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_user_id ON auth_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expiry ON auth_sessions(expires_at);
