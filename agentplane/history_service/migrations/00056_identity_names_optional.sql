-- +goose Up
-- History stops writing Identity names. A later migration drops the name columns.
ALTER TABLE session_history
    DROP CONSTRAINT history_writer_identity_complete,
    DROP CONSTRAINT history_execution_identity_complete;
DROP INDEX ix_history_execution_identity_recorded;
CREATE INDEX ix_history_execution_identity_recorded
    ON session_history (execution_identity_uid, recorded_position)
    WHERE execution_identity_uid IS NOT NULL;
