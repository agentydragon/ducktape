-- +goose Up
-- Current writers use next_environment_version() and environment_volume_attachment.
-- Both bind to the underlying objects by OID, including during the rolling update.
ALTER SEQUENCE sandbox_record_version RENAME TO environment_record_version;
ALTER TABLE environment_volume RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE environment_volume RENAME CONSTRAINT environment_volume_sandbox_uid_fkey TO environment_volume_environment_uid_fkey;
DROP VIEW sandbox_child_create;
