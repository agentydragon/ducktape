-- +goose Up
ALTER TABLE action_request ADD COLUMN run_as_identity_uid uuid;

-- +goose Down
ALTER TABLE action_request DROP COLUMN run_as_identity_uid;
