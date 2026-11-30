-- +goose Up
-- One Dispatcher-owned mailbox per Session, created in the Session's own transaction. Sessions that
-- predate this migration have no row until the active-inbox backfill creates one.
CREATE TABLE session_mailbox (
    session_id varchar PRIMARY KEY REFERENCES session (session_id) ON DELETE CASCADE,
    mailbox_id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid()
);
