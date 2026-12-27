-- +goose Up
ALTER TABLE thread ADD COLUMN title text NOT NULL DEFAULT '',
    ADD COLUMN title_revision bigint NOT NULL DEFAULT 0;

-- Only the operator can rename a Thread. Blank means the title was cleared.
CREATE TABLE thread_title_revision (
    thread_id uuid NOT NULL REFERENCES thread(thread_id),
    revision bigint NOT NULL,
    title text NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (thread_id, revision)
);

-- +goose Down
DROP TABLE thread_title_revision;
ALTER TABLE thread DROP COLUMN title, DROP COLUMN title_revision;
