ALTER TABLE devices DROP COLUMN IF EXISTS subscription_id;
DROP TABLE IF EXISTS subscriptions;
DROP TABLE IF EXISTS offerings;
ALTER TABLE legacy_subscriptions RENAME TO subscriptions;
ALTER INDEX idx_legacy_subscriptions_user_id RENAME TO idx_subscriptions_user_id;
