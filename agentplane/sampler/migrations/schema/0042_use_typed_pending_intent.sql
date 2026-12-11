-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Run the legacy-to-typed trigger for preexisting pending intents. The preceding
-- migration commits its table lock before the backfill starts.
UPDATE sampler_conversation SET pending = pending
WHERE pending IS NOT NULL AND pending <> 'null'::jsonb AND pending_intent_id IS NULL;

ALTER TABLE sampler_conversation VALIDATE CONSTRAINT sampler_conversation_pending_intent_check;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_invalidate_sampling_recovery_projection() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('agentplane.sampler_indexed_recovery_writer', TRUE) = 'on' THEN
        RETURN NULL;
    END IF;

    UPDATE sampler_intent AS intent
    SET dispatch_turn_id = NULL,
        dispatch_sequence = NULL
    FROM sampler_session AS session
    JOIN sampler_conversation AS conversation ON conversation.id = session.conversation_id
    WHERE session.id = NEW.session_id
      AND intent.id = conversation.pending_intent_id
      AND intent.effect_kind = 'sampling'
      AND intent.dispatch_turn_id IS NOT NULL;

    RETURN NULL;
END;
$$;
-- +goose StatementEnd
