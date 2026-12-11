-- +goose Up
SET LOCAL lock_timeout = '5s';

UPDATE sampler_conversation
SET transcript_control_json = transcript_control::json,
    active_control_json = active_control::json
WHERE (transcript_control IS NOT NULL AND transcript_control_json IS NULL)
   OR (active_control IS NOT NULL AND active_control_json IS NULL);
