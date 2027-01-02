-- +goose Up
-- These UIDs are projected from executor intent evidence, not from journal writer attribution.
ALTER TABLE session_history_summary ADD COLUMN executor_environment_uids text[] NOT NULL DEFAULT '{}';
