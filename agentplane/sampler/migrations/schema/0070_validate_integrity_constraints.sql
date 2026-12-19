-- +goose Up
-- Separate from 0069 so these scans hold only locks that allow application reads and writes.
SET LOCAL lock_timeout = '250ms';
ALTER TABLE sampler_conversation VALIDATE CONSTRAINT sampler_conversation_pending_intent_fk;
ALTER TABLE sampler_session VALIDATE CONSTRAINT sampler_session_active_command_fk;
ALTER TABLE sampler_intent VALIDATE CONSTRAINT sampler_intent_effect_kind_check;
