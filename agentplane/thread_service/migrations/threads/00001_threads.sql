-- +goose Up
CREATE TABLE thread (
    thread_id uuid PRIMARY KEY,
    agent_name text,
    agent_uid text,
    revoked boolean NOT NULL DEFAULT false,
    last_change bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK ((agent_name IS NULL) = (agent_uid IS NULL))
);
CREATE INDEX thread_member ON thread(agent_uid, thread_id) WHERE NOT revoked;

-- Each revision is also the immutable receipt for one mutation. The thread row
-- serializes allocation; position is the change number of the first revision.
CREATE TABLE revision (
    thread_id uuid NOT NULL REFERENCES thread,
    change_no bigint NOT NULL,
    message_id uuid NOT NULL,
    position bigint NOT NULL,
    revision bigint NOT NULL,
    by_agent boolean NOT NULL,
    request_key text NOT NULL,
    body text NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (thread_id, change_no),
    UNIQUE (thread_id, message_id, revision),
    UNIQUE (thread_id, by_agent, request_key)
);
CREATE INDEX revision_latest ON revision(thread_id, position DESC, revision DESC);
