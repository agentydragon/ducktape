-- +goose Up
-- Keep the last known active turn independently of the status checkpoint,
-- which advances even when activity is unknown or the Environment is down.
ALTER TABLE session_subscription ADD COLUMN last_observed_turn_id text;
