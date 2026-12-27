-- +goose Up
ALTER TABLE thread ADD COLUMN closed_at timestamptz,
    ADD COLUMN lifecycle_version bigint NOT NULL DEFAULT 0;

-- Each transition follows a known message prefix, even on an empty Thread.
CREATE TABLE thread_transition (
    thread_id uuid NOT NULL REFERENCES thread(thread_id),
    lifecycle_version bigint NOT NULL,
    after_change bigint NOT NULL,
    closed boolean NOT NULL,
    PRIMARY KEY (thread_id, lifecycle_version)
);

ALTER TABLE delivery_cursor ADD COLUMN lifecycle_version bigint NOT NULL DEFAULT 0,
    DROP CONSTRAINT delivery_cursor_after_change_check,
    ADD CHECK (after_change >= 0 AND (after_change > 0 OR lifecycle_version > 0));
