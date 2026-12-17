-- +goose Up
CREATE TABLE sampler_archived_call (
    conversation_id uuid NOT NULL REFERENCES sampler_conversation(id) ON DELETE CASCADE,
    call_id bytea NOT NULL CHECK (octet_length(call_id) BETWEEN 1 AND 256),
    encoding text NOT NULL CHECK (encoding IN ('freeform', 'json')),
    source_record bigint NOT NULL CHECK (source_record > 0),
    PRIMARY KEY (conversation_id, call_id)
);
