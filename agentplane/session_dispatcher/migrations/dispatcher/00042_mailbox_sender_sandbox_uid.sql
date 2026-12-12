-- +goose Up
-- A reused name cannot identify a historical sender. Existing messages and writes
-- from older replicas retain NULL. Provider events have no sender.
ALTER TABLE mailbox_entry ADD COLUMN sender_sandbox_uid text
    CHECK (sender_sandbox_uid IS NULL OR (kind = 2 AND sender_sandbox_uid <> ''));
