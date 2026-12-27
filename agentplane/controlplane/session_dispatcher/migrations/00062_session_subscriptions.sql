-- +goose Up
-- Keep the exact target and the last comparison separate from the owner's
-- subscription revision. Provider progress must not invalidate renewals.
CREATE TABLE session_subscription (
    subscription_id uuid PRIMARY KEY REFERENCES mailbox_subscription ON DELETE CASCADE,
    watched_session_id varchar NOT NULL REFERENCES session (session_id) ON DELETE CASCADE,
    observed_version bigint NOT NULL DEFAULT 0,
    observed_status bytea
);
CREATE INDEX session_subscription_target ON session_subscription (watched_session_id);
