-- +goose Up
-- The sender UID was a transitional ServiceAccount incarnation field. Current message identity is
-- sender_identity_{name,uid}; no serving writer or reader uses sender_uid anymore.
ALTER TABLE message DROP CONSTRAINT message_sender_identity_complete;
ALTER TABLE message DROP COLUMN sender_uid;
ALTER TABLE message ADD CONSTRAINT message_sender_identity_complete
    CHECK ((sender_identity_name IS NULL) = (sender_identity_uid IS NULL)
        AND (sender_identity_uid IS NULL OR (sender_identity_name <> '' AND sender_identity_uid <> '')));

-- Stale inbox observation was retired with ObserveStale. Existing values are historical and have no
-- current reader or writer.
ALTER TABLE inbox DROP COLUMN stale_check_at;
