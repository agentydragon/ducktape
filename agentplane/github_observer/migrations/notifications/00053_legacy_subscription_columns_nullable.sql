-- +goose Up
-- This release inserts subscriptions without the legacy columns. The previous
-- release (migration 52) still writes them but reads none of them. Dropping the
-- unique constraint also drops its index.
ALTER TABLE subscription
    ALTER COLUMN session_id DROP NOT NULL,
    ALTER COLUMN idempotency_key DROP NOT NULL,
    ALTER COLUMN version DROP NOT NULL,
    ALTER COLUMN cancelled DROP NOT NULL,
    DROP CONSTRAINT subscription_session_id_idempotency_key_key;
