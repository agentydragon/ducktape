-- +goose Up
-- Every Environment field now lives in typed columns; nothing reads or writes these since goose 59.
DROP TABLE environment_record_details;
ALTER TABLE environment_lifecycle
    DROP COLUMN stop_acknowledged,
    DROP COLUMN deletion_sessions_sealed;
