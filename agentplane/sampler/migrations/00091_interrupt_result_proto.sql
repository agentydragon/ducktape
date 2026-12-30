-- +goose Up
-- Cell, interrupt, sampling and compaction intents store binary agentplane.sampler.internal.intentrecord results;
-- cell and interrupt intents store binary requests too. Turn interrupts store a binary TurnInterruptResult and are
-- pending while they have neither result. Rows written before this migration keep their JSON.
ALTER TABLE sampler_interrupt
    ADD COLUMN result_proto bytea,
    ADD CONSTRAINT sampler_interrupt_one_result_check CHECK (result_json IS NULL OR result_proto IS NULL);

DROP INDEX sampler_interrupt_raw_pending_idx;
CREATE INDEX sampler_interrupt_pending_idx ON sampler_interrupt (conversation_id, generation)
    WHERE result_json IS NULL AND result_proto IS NULL;
