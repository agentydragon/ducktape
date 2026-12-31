-- +goose Up
-- The Identity whose Environments may attach the Volume. NULL only on a Volume created before Volumes had one.
ALTER TABLE environment_volume ADD COLUMN identity_uid uuid
    CONSTRAINT environment_volume_identity_uid_check CHECK (identity_uid <> '00000000-0000-0000-0000-000000000000'::uuid);
