-- +goose Up
-- The Dispatcher reads Environments by UID alone, so the next release can stop writing their names.
ALTER TABLE session_record ALTER COLUMN environment_name DROP NOT NULL;
ALTER TABLE session_placement DROP CONSTRAINT session_placement_check;
ALTER TABLE session_handoff ALTER COLUMN destination_name DROP NOT NULL;
ALTER TABLE dispatch_record ALTER COLUMN environment_name DROP NOT NULL;
ALTER TABLE dispatch_record DROP CONSTRAINT receipt_address_pair;
