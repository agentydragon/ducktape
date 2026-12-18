-- +goose Up
ALTER TABLE sampler_intent
    ADD CONSTRAINT sampler_intent_id_conversation_generation_key
    UNIQUE (id, conversation_id, generation);

CREATE TABLE sampler_tool_call (
    conversation_id uuid NOT NULL REFERENCES sampler_conversation(id) ON DELETE CASCADE,
    call_id bytea NOT NULL CHECK (octet_length(call_id) BETWEEN 1 AND 256),
    encoding text NOT NULL CHECK (encoding IN ('freeform', 'json')),
    source_record bigint NOT NULL CHECK (source_record > 0),
    PRIMARY KEY (conversation_id, call_id),
    CONSTRAINT sampler_tool_call_transcript_fk FOREIGN KEY (conversation_id, source_record)
        REFERENCES sampler_transcript_record(conversation_id, sequence) DEFERRABLE INITIALLY DEFERRED
);

-- Block archive inserts until the backfill and trigger are visible together.
LOCK TABLE sampler_archived_call IN SHARE ROW EXCLUSIVE MODE;

-- +goose StatementBegin
CREATE FUNCTION sampler_index_tool_call() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO sampler_tool_call (conversation_id, call_id, encoding, source_record)
    VALUES (NEW.conversation_id, NEW.call_id, NEW.encoding, NEW.source_record);
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_index_tool_call AFTER INSERT ON sampler_archived_call
    FOR EACH ROW EXECUTE FUNCTION sampler_index_tool_call();

INSERT INTO sampler_tool_call (conversation_id, call_id, encoding, source_record)
SELECT conversation_id, call_id, encoding, source_record
FROM sampler_archived_call;

CREATE TABLE sampler_tool_output (
    conversation_id uuid NOT NULL,
    call_id bytea NOT NULL,
    source_record bigint NOT NULL CHECK (source_record > 0),
    output_kind text NOT NULL CHECK (output_kind IN ('result', 'notification')),
    PRIMARY KEY (conversation_id, call_id, source_record),
    CONSTRAINT sampler_tool_output_call_fk FOREIGN KEY (conversation_id, call_id)
        REFERENCES sampler_tool_call(conversation_id, call_id) ON DELETE CASCADE,
    CONSTRAINT sampler_tool_output_transcript_fk FOREIGN KEY (conversation_id, source_record)
        REFERENCES sampler_transcript_record(conversation_id, sequence) DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE sampler_tool_execution (
    conversation_id uuid NOT NULL,
    call_id bytea NOT NULL,
    intent_id uuid NOT NULL,
    generation integer NOT NULL,
    effect_kind text NOT NULL CHECK (effect_kind IN ('cell', 'tool', 'executor', 'interrupt_process')),
    cell_id varchar,
    PRIMARY KEY (conversation_id, intent_id),
    CONSTRAINT sampler_tool_execution_call_fk FOREIGN KEY (conversation_id, call_id)
        REFERENCES sampler_tool_call(conversation_id, call_id) ON DELETE CASCADE,
    CONSTRAINT sampler_tool_execution_intent_fk FOREIGN KEY (intent_id, conversation_id, generation)
        REFERENCES sampler_intent(id, conversation_id, generation),
    CONSTRAINT sampler_tool_execution_cell_fk FOREIGN KEY (cell_id, conversation_id, generation)
        REFERENCES sampler_cell(id, conversation_id, generation)
);

CREATE UNIQUE INDEX sampler_tool_execution_cell_call_idx
    ON sampler_tool_execution (conversation_id, call_id)
    WHERE effect_kind = 'cell';
