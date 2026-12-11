-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE sampler_conversation
    ADD COLUMN pending_intent_id uuid,
    ADD COLUMN pending_intent_kind text,
    ADD CONSTRAINT sampler_conversation_pending_intent_check CHECK (
        (pending_intent_id IS NULL AND pending_intent_kind IS NULL)
        OR (pending_intent_id IS NOT NULL AND pending_intent_kind IS NOT NULL
            AND pending_intent_kind IN ('cell', 'sampling', 'compaction', 'interrupt'))
    ) NOT VALID;

-- Each writer names only its own columns in UPDATE. Assigning NEW fields does not
-- fire the other UPDATE OF trigger, so either version can set or clear the intent.
-- +goose StatementBegin
CREATE FUNCTION sampler_mirror_pending_from_legacy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' AND NEW.pending IS NULL THEN
        IF NEW.pending_intent_id IS NOT NULL THEN
            NEW.pending := jsonb_build_object('id', NEW.pending_intent_id, 'kind', NEW.pending_intent_kind);
        END IF;
    ELSE
        NEW.pending_intent_id := (NEW.pending->>'id')::uuid;
        NEW.pending_intent_kind := NEW.pending->>'kind';
        IF NEW.pending IS NOT NULL AND NEW.pending <> 'null'::jsonb
            AND (NEW.pending_intent_id IS NULL OR NEW.pending_intent_kind IS NULL) THEN
            RAISE EXCEPTION 'legacy pending intent is missing its ID or kind';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION sampler_mirror_pending_to_legacy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.pending := CASE WHEN NEW.pending_intent_id IS NOT NULL
        THEN jsonb_build_object('id', NEW.pending_intent_id, 'kind', NEW.pending_intent_kind) END;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sampler_mirror_pending_from_legacy
    BEFORE INSERT OR UPDATE OF pending ON sampler_conversation
    FOR EACH ROW EXECUTE FUNCTION sampler_mirror_pending_from_legacy();

CREATE TRIGGER sampler_mirror_pending_to_legacy
    BEFORE UPDATE OF pending_intent_id, pending_intent_kind ON sampler_conversation
    FOR EACH ROW EXECUTE FUNCTION sampler_mirror_pending_to_legacy();
