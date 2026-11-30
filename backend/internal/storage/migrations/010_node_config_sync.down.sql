ALTER TABLE nodes
    DROP COLUMN IF EXISTS last_config_error,
    DROP COLUMN IF EXISTS applied_hash,
    DROP COLUMN IF EXISTS applied_revision,
    DROP COLUMN IF EXISTS desired_hash,
    DROP COLUMN IF EXISTS desired_revision;
