-- +goose Up
-- Keep scheduling local to each delivery. Existing entries and older writers
-- retain the default quiet window, including every direct message.
ALTER TABLE mailbox_delivery ADD COLUMN batchable boolean NOT NULL DEFAULT false;

CREATE OR REPLACE VIEW mailbox_item AS
SELECT d.session_id, d.cursor, d.kind, d.created_at, d.provider, d.source_event_key, d.subscription_ids, c.payload,
    d.message_id, d.sender_identity_uid, d.idempotency_key, c.body, d.from_session, d.sender_environment_uid, d.batchable
FROM mailbox_delivery d JOIN mailbox_content c USING (content_id);
ALTER VIEW mailbox_item ALTER COLUMN batchable SET DEFAULT false;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mailbox_insert_entry() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF (NEW.kind = 1) <> (NEW.payload IS NOT NULL) THEN
        RAISE EXCEPTION 'Mailbox content does not match its kind' USING ERRCODE = '23514';
    END IF;
    INSERT INTO mailbox_delivery (session_id, cursor, kind, created_at, content_id, provider,
        source_event_key, subscription_ids, message_id, sender_identity_uid, idempotency_key, from_session,
        sender_environment_uid, batchable)
    VALUES (NEW.session_id, NEW.cursor, NEW.kind, NEW.created_at, mailbox_store_content(NEW),
        NEW.provider, NEW.source_event_key, NEW.subscription_ids, NEW.message_id, NEW.sender_identity_uid,
        NEW.idempotency_key, NEW.from_session, NEW.sender_environment_uid, NEW.batchable);
    RETURN NEW;
END
$$;
-- +goose StatementEnd
