-- +goose Up
-- Every live Volume has a storage pool. Retired rows only reserve their UIDs; those retired before
-- pools existed have none.
ALTER TABLE environment_volume ADD CONSTRAINT environment_volume_pool_check CHECK (retired OR pool_uid IS NOT NULL);
