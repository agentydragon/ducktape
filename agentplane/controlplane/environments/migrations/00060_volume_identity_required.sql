-- +goose Up
-- Every live Volume belongs to an Identity. A retired row keeps whatever it had, including none.
ALTER TABLE environment_volume ADD CONSTRAINT environment_volume_identity_uid_required
    CHECK (retired OR identity_uid IS NOT NULL);
