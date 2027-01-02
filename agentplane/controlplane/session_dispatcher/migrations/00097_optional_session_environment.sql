-- +goose Up
-- Central Sampler placement can omit the Environment. Existing rows are unchanged.
ALTER TABLE session_record ALTER COLUMN environment_uid DROP NOT NULL;
ALTER TABLE dispatch_record ALTER COLUMN environment_uid DROP NOT NULL;
