-- +goose Up
-- A conversation's environment context and context controls are binary agentplane.sampler.internal.conversationstate
-- EnvironmentContext and ContextControl messages. Migration 90 converts the JSON columns; nothing reads those afterwards.
-- An active control is NULL when the conversation has no active context; an empty message is zero bytes.
ALTER TABLE sampler_conversation
    ADD COLUMN environment_context_proto bytea,
    ADD COLUMN transcript_control_proto bytea NOT NULL DEFAULT ''::bytea,
    ADD COLUMN active_control_proto bytea;
