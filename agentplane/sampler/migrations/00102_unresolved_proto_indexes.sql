-- +goose Up
-- Every result is a proto once 99-101 finish, so readers test result_proto alone, which the indexes over both
-- columns cannot serve. Replicas of the previous release still read both columns during the roll, so their
-- indexes stay until the migration that drops result_json.
ALTER INDEX sampler_intent_unresolved_idx RENAME TO sampler_intent_unresolved_json_idx;
CREATE INDEX sampler_intent_unresolved_idx ON sampler_intent (conversation_id) WHERE result_proto IS NULL;

ALTER INDEX sampler_interrupt_pending_idx RENAME TO sampler_interrupt_pending_json_idx;
CREATE INDEX sampler_interrupt_pending_idx ON sampler_interrupt (conversation_id, generation) WHERE result_proto IS NULL;
