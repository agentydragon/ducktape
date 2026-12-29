-- +goose Up
-- Preserve the entry row type used by mailbox_store_content and the insert trigger.
ALTER TABLE public.mailbox_delivery RENAME COLUMN sender_sandbox TO sender_environment_name;
ALTER TABLE public.mailbox_delivery RENAME COLUMN sender_sandbox_uid TO sender_environment_uid;
ALTER VIEW public.mailbox_entry RENAME COLUMN sender_sandbox TO sender_environment_name;
ALTER VIEW public.mailbox_entry RENAME COLUMN sender_sandbox_uid TO sender_environment_uid;
ALTER VIEW public.mailbox_entry RENAME TO mailbox_item;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.mailbox_insert_entry() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF (NEW.kind = 1) <> (NEW.payload IS NOT NULL) THEN
        RAISE EXCEPTION 'Mailbox content does not match its kind' USING ERRCODE = '23514';
    END IF;
    INSERT INTO mailbox_delivery (session_id, cursor, kind, created_at, content_id, provider,
        source_event_key, subscription_ids, message_id, sender_identity_name, sender_identity_uid,
        sender_environment_name, idempotency_key, from_session, sender_environment_uid)
    VALUES (NEW.session_id, NEW.cursor, NEW.kind, NEW.created_at, mailbox_store_content(NEW),
        NEW.provider, NEW.source_event_key, NEW.subscription_ids, NEW.message_id,
        NEW.sender_identity_name, NEW.sender_identity_uid, NEW.sender_environment_name,
        NEW.idempotency_key, NEW.from_session, NEW.sender_environment_uid);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- Older Dispatchers still name both sender columns on insert. Keep their view
-- writable until all replicas use mailbox_item, with the same positional layout.
CREATE VIEW public.mailbox_entry AS
SELECT session_id, cursor, kind, created_at, provider, source_event_key, subscription_ids,
       payload, message_id, sender_identity_name, sender_identity_uid,
       sender_environment_name AS sender_sandbox, idempotency_key, body, from_session,
       sender_environment_uid AS sender_sandbox_uid
FROM public.mailbox_item;
