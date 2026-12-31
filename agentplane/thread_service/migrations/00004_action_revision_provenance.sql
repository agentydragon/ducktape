-- +goose Up
ALTER TABLE revision
    ADD COLUMN action_request_id uuid,
    ADD COLUMN action_execution_id uuid,
    ADD CONSTRAINT revision_action_provenance CHECK (
        (action_request_id IS NULL AND action_execution_id IS NULL) OR
        (NOT by_agent AND action_request_id IS NOT NULL AND action_execution_id IS NOT NULL)
    );

-- +goose Down
ALTER TABLE revision
    DROP CONSTRAINT revision_action_provenance,
    DROP COLUMN action_request_id,
    DROP COLUMN action_execution_id;
