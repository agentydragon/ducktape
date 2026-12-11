-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Migration 0033 switched the name used by both old and new binaries to plain json.
ALTER TABLE sampler_conversation DROP COLUMN environment_context_jsonb;
DROP FUNCTION sampler_environment_context_mirror();
