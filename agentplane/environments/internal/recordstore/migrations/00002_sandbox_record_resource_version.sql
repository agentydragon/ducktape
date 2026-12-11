-- +goose Up
-- Rows copied before resource versions were kept. Nothing reads them yet, and the leader's mirror copies every
-- Sandbox again when it starts.
DELETE FROM sandbox_record;
-- The Sandbox's resourceVersion: a decimal integer that orders writes to Sandboxes (KEP-5504). A write applies only
-- with a newer one, so a late or stale copy never replaces a newer record.
ALTER TABLE sandbox_record ADD COLUMN resource_version numeric NOT NULL;
