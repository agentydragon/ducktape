-- +goose Up
-- Each occurrence points at the immutable node, including its source wrapper.
-- Only original transcripts have ordinals. Projections and replacements still
-- share their prefixes without copying membership on each new request.
CREATE TABLE sampler_transcript_record (
    conversation_id uuid NOT NULL REFERENCES sampler_conversation(id) ON DELETE CASCADE,
    sequence bigint NOT NULL CHECK (sequence > 0),
    context_id text NOT NULL REFERENCES sampler_context(id),
    PRIMARY KEY (conversation_id, sequence)
);

CREATE TABLE sampler_compaction_adoption (
    conversation_id uuid NOT NULL REFERENCES sampler_conversation(id),
    intent_id uuid NOT NULL REFERENCES sampler_intent(id),
    source_context_id text REFERENCES sampler_context(id),
    replacement_context_id text NOT NULL REFERENCES sampler_context(id),
    transcript_sequence bigint NOT NULL CHECK (transcript_sequence >= 0),
    transcript_context_id text REFERENCES sampler_context(id),
    turn_complete boolean NOT NULL,
    PRIMARY KEY (conversation_id, intent_id),
    CHECK ((transcript_sequence = 0) = (transcript_context_id IS NULL))
);

-- Take the conversation writer lock before the backfill. A pre-existing
-- checkpoint has no known producing attempt and keeps a NULL pointer.
ALTER TABLE sampler_conversation ADD COLUMN current_adoption_id uuid,
    ADD FOREIGN KEY (id, current_adoption_id) REFERENCES sampler_compaction_adoption(conversation_id, intent_id);

-- Both generations publish the transcript by advancing the head under the
-- conversation lock. Walk only newly appended nodes, even on recovery paths
-- that never materialize the transcript. Reject branches and truncated chains.
-- +goose StatementBegin
CREATE FUNCTION sampler_index_transcript(cid uuid, style text, head text, prior text)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    node text := head;
    parent text;
    ordinal bigint;
    expected bigint;
BEGIN
    WHILE node IS DISTINCT FROM prior LOOP
        SELECT parent_id, item_count INTO STRICT parent, ordinal
        FROM sampler_context WHERE id=node AND api=style;
        IF expected IS NOT NULL AND ordinal <> expected THEN
            RAISE EXCEPTION 'Broken transcript chain in conversation %', cid;
        END IF;
        INSERT INTO sampler_transcript_record VALUES (cid, ordinal, node);
        expected := ordinal - 1;
        node := parent;
    END LOOP;
    IF prior IS NULL AND expected <> 0 OR prior IS NOT NULL AND NOT EXISTS (
        SELECT FROM sampler_transcript_record
        WHERE conversation_id=cid AND sequence=expected AND context_id=prior
    ) THEN
        RAISE EXCEPTION 'Transcript does not extend conversation %', cid;
    END IF;
END $$;
-- +goose StatementEnd

SELECT sampler_index_transcript(id, api, transcript_context_id, NULL)
FROM sampler_conversation WHERE transcript_context_id IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION sampler_publish_transcript() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.transcript_context_id IS DISTINCT FROM OLD.transcript_context_id THEN
        PERFORM sampler_index_transcript(NEW.id, NEW.api, NEW.transcript_context_id, OLD.transcript_context_id);
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_publish_transcript AFTER INSERT OR UPDATE OF transcript_context_id
    ON sampler_conversation FOR EACH ROW EXECUTE FUNCTION sampler_publish_transcript();

-- An older binary can adopt a replacement without recording its provenance.
-- Invalidate the previous pointer when publishing the replacement. New writers
-- install the new pointer immediately afterwards in the same transaction.
-- +goose StatementBegin
CREATE FUNCTION sampler_clear_adoption() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- Rejection and recovery can persist the unchanged active view while
    -- settling a failed attempt. They must keep the preceding adoption.
    IF EXISTS (SELECT FROM sampler_intent WHERE id=OLD.pending_intent_id
        AND result_json IS NOT NULL AND provider_result_status IS NULL AND provider_failure_class IS NULL) THEN
        NEW.current_adoption_id := NULL;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_clear_adoption BEFORE UPDATE OF active_context_id ON sampler_conversation
    FOR EACH ROW WHEN (OLD.current_adoption_id IS NOT NULL AND OLD.pending_intent_kind = 'compaction' AND NEW.pending_intent_id IS NULL)
    EXECUTE FUNCTION sampler_clear_adoption();
