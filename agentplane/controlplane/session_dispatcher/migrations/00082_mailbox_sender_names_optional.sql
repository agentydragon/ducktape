-- +goose Up
-- The Dispatcher names a message's sender by UID alone, so the next release can stop writing the stored names.
ALTER TABLE mailbox_delivery DROP CONSTRAINT mailbox_delivery_check1, ADD CONSTRAINT mailbox_delivery_kind_check CHECK (
    (kind = 1 AND provider IS NOT NULL AND source_event_key IS NOT NULL AND subscription_ids IS NOT NULL
        AND message_id IS NULL AND sender_identity_uid IS NULL AND idempotency_key IS NULL AND from_session IS NULL)
    OR (kind = 2 AND provider IS NULL AND source_event_key IS NULL AND subscription_ids IS NULL
        AND message_id IS NOT NULL AND sender_identity_uid IS NOT NULL AND idempotency_key IS NOT NULL));
-- A retry is found by sender UID and key, so the key is unique per sender UID.
CREATE UNIQUE INDEX mailbox_delivery_sender_key ON mailbox_delivery (session_id, sender_identity_uid, idempotency_key) WHERE kind = 2;
DROP INDEX mailbox_delivery_message_key;
