-- +goose Up
ALTER TABLE environment_create_receipt ADD COLUMN creator_identity_uid uuid;

-- +goose Down
ALTER TABLE environment_create_receipt DROP COLUMN creator_identity_uid;
