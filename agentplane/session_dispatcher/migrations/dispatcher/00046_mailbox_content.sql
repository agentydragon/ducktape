-- +goose Up
-- Keep mailbox_entry as the read/write interface across rolling upgrades.
-- Copy under one lock so no append or subscription merge can fall between
-- the snapshot and the switch. Dropping the old heap frees its TOAST data.
LOCK TABLE mailbox_entry IN ACCESS EXCLUSIVE MODE;

CREATE TABLE mailbox_content (
    content_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    payload bytea,
    body text,
    CHECK (num_nonnulls(payload, body) = 1)
);

CREATE TABLE mailbox_delivery (
    session_id varchar NOT NULL REFERENCES session_mailbox(session_id) ON DELETE CASCADE,
    cursor bigint NOT NULL CHECK (cursor > 0),
    kind integer NOT NULL,
    created_at timestamptz NOT NULL,
    content_id uuid NOT NULL DEFAULT gen_random_uuid(),
    provider varchar,
    source_event_key varchar,
    subscription_ids text[],
    message_id uuid,
    sender_identity_name varchar,
    sender_identity_uid varchar,
    sender_sandbox varchar,
    idempotency_key varchar,
    from_session varchar,
    sender_sandbox_uid text,
    PRIMARY KEY (session_id, cursor),
    CHECK (sender_sandbox_uid IS NULL OR (kind = 2 AND sender_sandbox_uid <> '')),
    CHECK (
        (kind = 1 AND provider IS NOT NULL AND source_event_key IS NOT NULL
            AND subscription_ids IS NOT NULL AND message_id IS NULL
            AND sender_identity_name IS NULL AND sender_identity_uid IS NULL
            AND sender_sandbox IS NULL AND idempotency_key IS NULL AND from_session IS NULL)
        OR
        (kind = 2 AND provider IS NULL AND source_event_key IS NULL
            AND subscription_ids IS NULL AND message_id IS NOT NULL
            AND sender_identity_name IS NOT NULL AND sender_identity_uid IS NOT NULL
            AND sender_sandbox IS NOT NULL AND idempotency_key IS NOT NULL)
    )
);

INSERT INTO mailbox_delivery (session_id, cursor, kind, created_at, provider, source_event_key,
    subscription_ids, message_id, sender_identity_name, sender_identity_uid, sender_sandbox,
    idempotency_key, from_session, sender_sandbox_uid)
SELECT session_id, cursor, kind, created_at, provider, source_event_key, subscription_ids,
    message_id, sender_identity_name, sender_identity_uid, sender_sandbox, idempotency_key,
    from_session, sender_sandbox_uid
FROM mailbox_entry;

INSERT INTO mailbox_content (content_id, payload, body)
SELECT d.content_id, e.payload, e.body
FROM mailbox_delivery d JOIN mailbox_entry e USING (session_id, cursor);

ALTER TABLE mailbox_delivery ALTER COLUMN content_id DROP DEFAULT,
    ADD FOREIGN KEY (content_id) REFERENCES mailbox_content(content_id);
CREATE INDEX mailbox_delivery_content ON mailbox_delivery (content_id);
CREATE UNIQUE INDEX mailbox_delivery_event_key ON mailbox_delivery (session_id, provider, source_event_key)
    WHERE kind = 1;
CREATE UNIQUE INDEX mailbox_delivery_message_id ON mailbox_delivery (message_id) WHERE kind = 2;
CREATE UNIQUE INDEX mailbox_delivery_message_key ON mailbox_delivery
    (session_id, sender_identity_name, sender_identity_uid, idempotency_key) WHERE kind = 2;

DROP TABLE mailbox_entry;
CREATE VIEW mailbox_entry AS
SELECT d.session_id, d.cursor, d.kind, d.created_at, d.provider, d.source_event_key,
    d.subscription_ids, c.payload, d.message_id, d.sender_identity_name, d.sender_identity_uid,
    d.sender_sandbox, d.idempotency_key, c.body, d.from_session, d.sender_sandbox_uid
FROM mailbox_delivery d JOIN mailbox_content c USING (content_id);
ALTER VIEW mailbox_entry ALTER COLUMN created_at SET DEFAULT now();

-- +goose StatementBegin
CREATE FUNCTION mailbox_store_content(e mailbox_entry) RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE
    stored_id uuid;
BEGIN
    INSERT INTO mailbox_content (payload, body) VALUES (e.payload, e.body)
    RETURNING content_id INTO stored_id;
    RETURN stored_id;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION mailbox_insert_entry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.kind = 1) <> (NEW.payload IS NOT NULL) THEN
        RAISE EXCEPTION 'Mailbox content does not match its kind' USING ERRCODE = '23514';
    END IF;
    INSERT INTO mailbox_delivery (session_id, cursor, kind, created_at, content_id, provider,
        source_event_key, subscription_ids, message_id, sender_identity_name, sender_identity_uid,
        sender_sandbox, idempotency_key, from_session, sender_sandbox_uid)
    VALUES (NEW.session_id, NEW.cursor, NEW.kind, NEW.created_at, mailbox_store_content(NEW),
        NEW.provider, NEW.source_event_key, NEW.subscription_ids, NEW.message_id,
        NEW.sender_identity_name, NEW.sender_identity_uid, NEW.sender_sandbox,
        NEW.idempotency_key, NEW.from_session, NEW.sender_sandbox_uid);
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER mailbox_insert INSTEAD OF INSERT ON mailbox_entry
    FOR EACH ROW EXECUTE FUNCTION mailbox_insert_entry();

-- Subscription replay is the only mutation the store makes to an entry.
CREATE RULE mailbox_merge_subscriptions AS ON UPDATE TO mailbox_entry DO INSTEAD
    UPDATE mailbox_delivery SET subscription_ids = NEW.subscription_ids
    WHERE session_id = OLD.session_id AND cursor = OLD.cursor;

-- Retention deletes Sessions, cascading through session_mailbox to deliveries.
-- +goose StatementBegin
CREATE FUNCTION mailbox_release_content() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM mailbox_content WHERE content_id = OLD.content_id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER mailbox_release AFTER DELETE ON mailbox_delivery
    FOR EACH ROW EXECUTE FUNCTION mailbox_release_content();
