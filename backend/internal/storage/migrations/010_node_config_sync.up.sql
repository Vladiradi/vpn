-- Track desired and acknowledged XRay configuration snapshots.
ALTER TABLE nodes
    ADD COLUMN IF NOT EXISTS desired_revision BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS desired_hash VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS applied_revision BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS applied_hash VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_config_error TEXT;
