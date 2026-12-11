-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE thread_history_summary DROP COLUMN attached_jsonb, DROP COLUMN end_jsonb;
ALTER TABLE thread_entity DROP COLUMN state_jsonb;

-- +goose Down
-- Restore the column slots for older Down migrations to populate from plain JSON.
ALTER TABLE thread_history_summary ADD COLUMN attached_jsonb jsonb, ADD COLUMN end_jsonb jsonb;
ALTER TABLE thread_entity ADD COLUMN state_jsonb jsonb;
