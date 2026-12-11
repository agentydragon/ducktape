-- +goose Up
SET LOCAL lock_timeout = '5s';

-- All serving versions use these names and decode the returned bytes in Go.
-- Keep the table lock to metadata changes; 0044 has already copied the values.
LOCK TABLE sampler_conversation IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER sampler_mirror_context_control ON sampler_conversation;
DROP FUNCTION sampler_mirror_context_control();

ALTER TABLE sampler_conversation DROP COLUMN transcript_control, DROP COLUMN active_control;
ALTER TABLE sampler_conversation RENAME COLUMN transcript_control_json TO transcript_control;
ALTER TABLE sampler_conversation RENAME COLUMN active_control_json TO active_control;
