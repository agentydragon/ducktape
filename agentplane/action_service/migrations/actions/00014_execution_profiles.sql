-- +goose Up
ALTER TABLE action_request
    ADD COLUMN execution_profile JSONB,
    ADD CONSTRAINT action_request_execution_profile_object CHECK (
        execution_profile IS NULL OR jsonb_typeof(execution_profile) = 'object'
    );

COMMENT ON COLUMN action_request.execution_profile IS
    'Non-secret snapshot of the authority context admitted for this request; NULL means the Action was unprofiled.';
