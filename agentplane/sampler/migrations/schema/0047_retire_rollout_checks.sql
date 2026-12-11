-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Retained journals with incomplete projections still use journal replay.
-- Every supported serving binary already maintains the projection on append.
DROP TRIGGER IF EXISTS sampler_event_invalidates_sampling_recovery_projection ON sampler_event;
DROP FUNCTION IF EXISTS sampler_invalidate_sampling_recovery_projection();

-- The previous binary calls this function at startup. Keep that rollback path
-- without rescanning sampler_intent: migration 0038 validated the same invariant.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_effect_backfill_ready() RETURNS boolean
LANGUAGE SQL STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'sampler_intent'::regclass
          AND conname = 'sampler_intent_effect_input_check' AND convalidated
    );
$$;
-- +goose StatementEnd
