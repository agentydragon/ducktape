-- +goose Up
-- One Dispatcher-owned mailbox per Session, created in the Session's own transaction. Sessions that
-- predate this migration have no row until the active-inbox backfill creates one.
-- `last_cursor` is the highest assigned entry cursor; entries are numbered 1.. without gaps.
-- `acknowledged` is the highest cursor the Session has acknowledged.
CREATE TABLE session_mailbox (
    session_id varchar PRIMARY KEY REFERENCES session (session_id) ON DELETE CASCADE,
    mailbox_id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    last_cursor bigint NOT NULL DEFAULT 0 CHECK (last_cursor >= 0),
    acknowledged bigint NOT NULL DEFAULT 0 CHECK (acknowledged >= 0),
    CONSTRAINT session_mailbox_acknowledged_within_cursor CHECK (acknowledged <= last_cursor)
);

-- An entry is a provider event (kind 1) or a direct message (kind 2). Event content is immutable
-- provider payload; message content is the verified sender and body.
CREATE TABLE mailbox_entry (
    session_id varchar NOT NULL REFERENCES session_mailbox (session_id) ON DELETE CASCADE,
    cursor bigint NOT NULL CHECK (cursor > 0),
    kind integer NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    provider varchar,
    source_event_key varchar,
    subscription_ids text[],
    payload bytea,
    message_id uuid,
    sender_identity_name varchar,
    sender_identity_uid varchar,
    sender_sandbox varchar,
    idempotency_key varchar,
    body text,
    from_session varchar,
    PRIMARY KEY (session_id, cursor),
    CONSTRAINT mailbox_entry_content_shape CHECK (
        (kind = 1
            AND provider IS NOT NULL AND source_event_key IS NOT NULL
            AND subscription_ids IS NOT NULL AND payload IS NOT NULL
            AND message_id IS NULL AND sender_identity_name IS NULL AND sender_identity_uid IS NULL
            AND sender_sandbox IS NULL AND idempotency_key IS NULL AND body IS NULL AND from_session IS NULL)
        OR (kind = 2
            AND provider IS NULL AND source_event_key IS NULL AND subscription_ids IS NULL AND payload IS NULL
            AND message_id IS NOT NULL AND sender_identity_name IS NOT NULL AND sender_identity_uid IS NOT NULL
            AND sender_sandbox IS NOT NULL AND idempotency_key IS NOT NULL AND body IS NOT NULL))
);
CREATE UNIQUE INDEX mailbox_entry_event_key ON mailbox_entry (session_id, provider, source_event_key) WHERE kind = 1;
CREATE UNIQUE INDEX mailbox_entry_message_key
    ON mailbox_entry (session_id, sender_identity_name, sender_identity_uid, idempotency_key) WHERE kind = 2;
CREATE UNIQUE INDEX mailbox_entry_message_id ON mailbox_entry (message_id) WHERE kind = 2;
