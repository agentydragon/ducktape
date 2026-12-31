-- +goose Up
ALTER TABLE action_request ADD COLUMN run_as_identity_uid uuid;

-- CLEANUP(added 2026-12-31): Drop action_request.acting_identity_uid in a separate migration once every deployed
-- Action Service replica uses run_as_identity_uid and SELECT statements no longer name acting_identity_uid.

-- +goose Down
ALTER TABLE action_request DROP COLUMN run_as_identity_uid;
