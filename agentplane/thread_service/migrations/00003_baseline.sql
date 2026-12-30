-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM thread_service_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('thread_service_goose_version', 'thread_service_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'thread_service v3 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

CREATE TABLE thread (
    thread_id uuid PRIMARY KEY,
    agent_name text,
    agent_uid text,
    revoked boolean DEFAULT false NOT NULL,
    last_change bigint DEFAULT 0 NOT NULL,
    created_at timestamptz DEFAULT clock_timestamp() NOT NULL,
    closed_at timestamptz,
    lifecycle_version bigint DEFAULT 0 NOT NULL,
    CHECK ((agent_name IS NULL) = (agent_uid IS NULL))
);

CREATE INDEX thread_member ON thread (agent_uid, thread_id) WHERE NOT revoked;

-- Every version of every message, numbered in the order the Thread changed.
CREATE TABLE revision (
    thread_id uuid REFERENCES thread,
    change_no bigint,
    message_id uuid NOT NULL,
    position bigint NOT NULL,
    revision bigint NOT NULL,
    by_agent boolean NOT NULL,
    request_key text NOT NULL,
    body text NOT NULL,
    recorded_at timestamptz DEFAULT clock_timestamp() NOT NULL,
    PRIMARY KEY (thread_id, change_no),
    UNIQUE (thread_id, by_agent, request_key),
    UNIQUE (thread_id, message_id, revision)
);

CREATE INDEX revision_latest ON revision (thread_id, position DESC, revision DESC);

-- Each closing or reopening, placed after the message change it followed.
CREATE TABLE thread_transition (
    thread_id uuid REFERENCES thread,
    lifecycle_version bigint,
    after_change bigint NOT NULL,
    closed boolean NOT NULL,
    PRIMARY KEY (thread_id, lifecycle_version)
);

CREATE TABLE delivery_cursor (
    subscription_id uuid PRIMARY KEY,
    thread_id uuid NOT NULL REFERENCES thread,
    after_change bigint NOT NULL,
    lifecycle_version bigint DEFAULT 0 NOT NULL,
    CHECK (after_change >= 0 AND (after_change > 0 OR lifecycle_version > 0))
);
