-- +goose Up
-- The previous release (migration 53) neither reads nor writes these columns.
DROP INDEX subscription_session_owner_idx;
ALTER TABLE subscription
    DROP COLUMN session_id,
    DROP COLUMN idempotency_key,
    DROP COLUMN version,
    DROP COLUMN cancelled;
-- Created outside these migrations during the November 2026 inbox retirement. It holds only Session IDs
-- and timestamps, and no release reads it.
DROP TABLE IF EXISTS archived_inbox_migration;
