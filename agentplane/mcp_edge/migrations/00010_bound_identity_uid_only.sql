-- +goose Up
-- A Connection's bound identity is identified by UID alone. The name column
-- stays nullable for rows written before this change; new writes leave it
-- NULL. The check therefore only requires a UID when a binding exists.
ALTER TABLE external_connection DROP CONSTRAINT bound_identity_complete;
ALTER TABLE external_connection ADD CONSTRAINT bound_identity_complete CHECK (
    (bound_identity_uid IS NOT NULL OR bound_identity_name IS NULL)
    AND bound_identity_name IS DISTINCT FROM ''
);
-- Grants record the Identity chosen at consent, also by UID alone.
ALTER TABLE external_connection_grant DROP CONSTRAINT original_identity_complete;
ALTER TABLE external_connection_grant ADD CONSTRAINT original_identity_complete CHECK (
    (original_identity_uid IS NOT NULL OR original_identity_name IS NULL)
    AND original_identity_name IS DISTINCT FROM ''
);
ALTER TABLE external_connection_grant ALTER COLUMN original_identity_name DROP NOT NULL;
ALTER TABLE external_connection_grant ALTER COLUMN original_identity_uid DROP NOT NULL;
