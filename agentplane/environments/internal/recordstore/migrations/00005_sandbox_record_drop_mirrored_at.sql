-- +goose Up
-- The rows are the only Sandbox records: nothing mirrors them, sweeps them or reads when they were mirrored.
ALTER TABLE sandbox_record DROP COLUMN mirrored_at;
