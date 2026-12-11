-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Roll out the sampler that reads and writes the typed pair before applying
-- this migration. The mirrors preserve parity until the metadata switch.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM sampler_conversation
        WHERE pending_intent_id IS DISTINCT FROM (pending->>'id')::uuid
           OR pending_intent_kind IS DISTINCT FROM pending->>'kind'
           OR (NULLIF(pending, 'null'::jsonb) IS NOT NULL AND pending_intent_id IS NULL)
    ) THEN
        RAISE EXCEPTION 'legacy and typed pending intents disagree; legacy column was not dropped';
    END IF;
END;
$$;
-- +goose StatementEnd

LOCK TABLE sampler_conversation IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER sampler_mirror_pending_from_legacy ON sampler_conversation;
DROP TRIGGER sampler_mirror_pending_to_legacy ON sampler_conversation;
DROP FUNCTION sampler_mirror_pending_from_legacy();
DROP FUNCTION sampler_mirror_pending_to_legacy();
ALTER TABLE sampler_conversation DROP COLUMN pending;
