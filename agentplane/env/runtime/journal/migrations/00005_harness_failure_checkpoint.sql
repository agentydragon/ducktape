-- +goose Up
-- NULL through_cursor means that the retained events have not yet been scanned.
ALTER TABLE checkpoint ADD COLUMN harness_failure_cursor INTEGER;
ALTER TABLE checkpoint ADD COLUMN harness_failure_through_cursor INTEGER;
CREATE TABLE harness_failure_backfill (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    through_cursor INTEGER NOT NULL,
    next_cursor INTEGER NOT NULL
);
