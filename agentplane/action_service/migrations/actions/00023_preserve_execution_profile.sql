-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE action_request
    DROP CONSTRAINT action_request_execution_profile_object,
    ALTER COLUMN execution_profile TYPE json USING execution_profile::json,
    ADD CONSTRAINT action_request_execution_profile_object CHECK (
        execution_profile IS NULL OR json_typeof(execution_profile) = 'object'
    );
