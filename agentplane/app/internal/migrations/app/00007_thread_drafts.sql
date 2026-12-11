-- +goose Up
-- Dispatcher-owned Sessions need not have App thread metadata.
CREATE TABLE thread_draft_revision (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    revision_id uuid NOT NULL,
    body text CHECK (octet_length(body) BETWEEN 1 AND 262144),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    separated boolean NOT NULL DEFAULT false,
    PRIMARY KEY (thread_id, operator_issuer, operator_subject, revision_id)
);
-- Retired revisions retain only metadata, so delayed retries cannot restore their text.
CREATE INDEX thread_draft_visible ON thread_draft_revision
    (thread_id, operator_issuer, operator_subject, updated_at DESC)
    WHERE body IS NOT NULL;
