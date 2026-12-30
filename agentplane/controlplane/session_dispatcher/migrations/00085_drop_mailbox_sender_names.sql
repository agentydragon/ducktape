-- +goose Up
-- No Dispatcher image reads or writes the mailbox sender names. mailbox_item selects them and
-- mailbox_store_content takes its row type, so both are rebuilt without them; the view's trigger
-- and rule go with it.
DROP FUNCTION public.mailbox_store_content(public.mailbox_item);
DROP VIEW mailbox_item;
ALTER TABLE mailbox_delivery DROP COLUMN sender_identity_name, DROP COLUMN sender_environment_name;

CREATE VIEW mailbox_item AS
SELECT d.session_id, d.cursor, d.kind, d.created_at, d.provider, d.source_event_key, d.subscription_ids, c.payload,
    d.message_id, d.sender_identity_uid, d.idempotency_key, c.body, d.from_session, d.sender_environment_uid
FROM mailbox_delivery d JOIN mailbox_content c USING (content_id);
ALTER TABLE ONLY mailbox_item ALTER COLUMN created_at SET DEFAULT now();

-- +goose StatementBegin
CREATE FUNCTION mailbox_store_content(e mailbox_item) RETURNS uuid
    LANGUAGE plpgsql
    AS $$
DECLARE
    stored_id uuid;
    same_payload boolean;
    fingerprint bytea := mailbox_event_digest(e.provider, e.source_event_key, e.payload);
BEGIN
    IF e.kind = 2 THEN
        INSERT INTO mailbox_content (body) VALUES (e.body) RETURNING content_id INTO stored_id;
        RETURN stored_id;
    END IF;
    IF e.body IS NOT NULL THEN
        RAISE EXCEPTION 'Event cannot contain a message body' USING ERRCODE = '23514';
    END IF;
    LOOP
        -- Hold the reference until the delivery FK is in place. A competing
        -- insert or last-reference deletion can win between statements.
        SELECT content_id, payload = e.payload INTO stored_id, same_payload
        FROM mailbox_content WHERE event_digest = fingerprint FOR KEY SHARE;
        IF FOUND THEN
            IF NOT same_payload THEN
                RAISE EXCEPTION 'Mailbox event digest collision';
            END IF;
            RETURN stored_id;
        END IF;
        INSERT INTO mailbox_content (event_digest, payload) VALUES (fingerprint, e.payload)
        ON CONFLICT (event_digest) WHERE event_digest IS NOT NULL DO NOTHING
        RETURNING content_id INTO stored_id;
        IF FOUND THEN
            RETURN stored_id;
        END IF;
    END LOOP;
END
$$;
-- +goose StatementEnd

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
        sender_environment_uid)
    VALUES (NEW.session_id, NEW.cursor, NEW.kind, NEW.created_at, mailbox_store_content(NEW),
        NEW.provider, NEW.source_event_key, NEW.subscription_ids, NEW.message_id, NEW.sender_identity_uid,
        NEW.idempotency_key, NEW.from_session, NEW.sender_environment_uid);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE RULE mailbox_merge_subscriptions AS
    ON UPDATE TO mailbox_item DO INSTEAD UPDATE mailbox_delivery SET subscription_ids = NEW.subscription_ids
    WHERE mailbox_delivery.session_id = OLD.session_id AND mailbox_delivery.cursor = OLD.cursor;

CREATE TRIGGER mailbox_insert INSTEAD OF INSERT ON mailbox_item FOR EACH ROW EXECUTE FUNCTION mailbox_insert_entry();
