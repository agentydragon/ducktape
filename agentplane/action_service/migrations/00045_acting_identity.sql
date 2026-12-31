-- +goose Up
ALTER TABLE action_request ADD COLUMN acting_identity_uid uuid;

-- +goose Down
ALTER TABLE action_request DROP COLUMN acting_identity_uid;
