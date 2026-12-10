-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Rollout gate: every supported serving binary must already use the raw
-- columns and typed control. Run this check before taking DDL write locks.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT sampler_effect_backfill_ready() THEN
        RAISE EXCEPTION 'sampler effect JSON backfill is incomplete; legacy columns were not dropped';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS sampler_mirror_effect_control ON sampler_intent;
DROP TRIGGER IF EXISTS sampler_mirror_raw_intent ON sampler_intent;
DROP TRIGGER IF EXISTS sampler_mirror_raw_interrupt ON sampler_interrupt;

-- Replace the startup check before the legacy columns disappear. The same
-- serving binary can start against both schemas, including during rollback.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_effect_backfill_ready() RETURNS boolean
LANGUAGE SQL STABLE AS $$
    SELECT NOT EXISTS (
        SELECT 1 FROM sampler_intent WHERE effect_kind IS NULL OR request_json IS NULL
    );
$$;
-- +goose StatementEnd

-- The journal trigger for legacy appenders still protects recovery projections.
-- Point it at the typed kind before removing the old request.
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
      AND intent.id::text = conversation.pending->>'id'
      AND intent.effect_kind = 'sampling'
      AND intent.dispatch_turn_id IS NOT NULL;

    RETURN NULL;
END;
$$;
-- +goose StatementEnd

ALTER TABLE sampler_intent
    DROP CONSTRAINT sampler_intent_provider_attempt_fields_check,
    DROP COLUMN request,
    DROP COLUMN result;
ALTER TABLE sampler_intent
    RENAME CONSTRAINT sampler_intent_typed_provider_attempt_fields_check TO sampler_intent_provider_attempt_fields_check;
ALTER TABLE sampler_interrupt DROP COLUMN result;

DROP FUNCTION sampler_mirror_effect_control();
DROP FUNCTION sampler_mirror_raw_intent();
DROP FUNCTION sampler_mirror_raw_interrupt();
DROP FUNCTION sampler_effect_compat(json, jsonb);
