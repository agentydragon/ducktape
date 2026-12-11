-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE oauth_registered_client DROP COLUMN metadata_jsonb;

-- +goose Down
-- Migration 00005 restores this column from metadata when reverting its cutover.
ALTER TABLE oauth_registered_client ADD COLUMN metadata_jsonb jsonb;
