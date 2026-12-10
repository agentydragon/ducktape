-- +goose NO TRANSACTION
-- +goose Up
-- Build replacement indexes without holding up writes to the effect tables.
-- Remove an invalid index left by a cancelled concurrent build on retry.
DROP INDEX CONCURRENTLY IF EXISTS sampler_intent_raw_unresolved_idx;
CREATE INDEX CONCURRENTLY sampler_intent_raw_unresolved_idx
    ON sampler_intent(conversation_id) WHERE result_json IS NULL;

DROP INDEX CONCURRENTLY IF EXISTS sampler_interrupt_raw_pending_idx;
CREATE INDEX CONCURRENTLY sampler_interrupt_raw_pending_idx
    ON sampler_interrupt(conversation_id, generation) WHERE result_json IS NULL;
