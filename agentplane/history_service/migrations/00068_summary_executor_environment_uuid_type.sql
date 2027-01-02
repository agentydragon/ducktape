-- +goose Up
ALTER TABLE session_history_summary ALTER COLUMN executor_environment_uids DROP DEFAULT;
ALTER TABLE session_history_summary
    ALTER COLUMN executor_environment_uids TYPE uuid[] USING executor_environment_uids::uuid[];
ALTER TABLE session_history_summary ALTER COLUMN executor_environment_uids SET DEFAULT '{}'::uuid[];
