-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Older replicas write the Sandbox document without touching these columns. Include the
-- corresponding name so a reader can detect an old spec write that changed the binding.
ALTER TABLE sandbox_record
    ADD COLUMN acting_identity_uid uuid,
    ADD COLUMN acting_identity_name text,
    ADD CHECK (num_nonnulls(acting_identity_uid, acting_identity_name) IN (0, 2));
