-- +goose Up
CREATE TABLE sampler_archived_call (
    conversation_id uuid NOT NULL REFERENCES sampler_conversation(id) ON DELETE CASCADE,
    call_id bytea NOT NULL,
    -- Index a fixed-width key because provider call IDs can exceed the B-tree value limit.
    call_id_hash bytea GENERATED ALWAYS AS (sha256(call_id)) STORED,
    encoding text NOT NULL CHECK (encoding IN ('freeform', 'json')),
    source_record bigint NOT NULL CHECK (source_record > 0),
    PRIMARY KEY (conversation_id, call_id_hash)
);
