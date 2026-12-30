-- +goose Up
-- execution_profile_proto holds the snapshot. Dropping the column drops its object check too.
ALTER TABLE action_request DROP COLUMN execution_profile;
