-- +goose Up
-- Migration 90 copied these into the conversationstate proto columns.
ALTER TABLE sampler_conversation
    DROP COLUMN environment_context,
    DROP COLUMN transcript_control,
    DROP COLUMN active_control;
