-- +goose Up
-- Writers from here on fill only the typed columns: they stop writing environment_record_details and
-- the lifecycle flags that duplicate them, which a later migration drops with the table.
ALTER TABLE environment_idle_blocker
    ALTER COLUMN position SET NOT NULL,
    ADD CONSTRAINT environment_idle_blocker_position_key UNIQUE (environment_uid, position);
ALTER TABLE environment_lifecycle
    ALTER COLUMN stop_acknowledged DROP NOT NULL,
    ALTER COLUMN deletion_sessions_sealed DROP NOT NULL;
