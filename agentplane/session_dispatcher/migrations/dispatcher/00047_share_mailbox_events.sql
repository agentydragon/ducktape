-- +goose Up
-- Writers through the view must switch to the new allocator at the same
-- point as the backfill. Lock the view and both underlying tables.
LOCK TABLE mailbox_entry IN ACCESS EXCLUSIVE MODE;

-- Hash the three fields separately so boundaries cannot be ambiguous.
-- An event key is only unique within a mailbox. Include the bytes because
-- two recipients can have different representations of the same event.
-- +goose StatementBegin
CREATE FUNCTION mailbox_event_digest(provider text, event_key text, payload bytea)
RETURNS bytea LANGUAGE sql STRICT STABLE AS $$
    SELECT sha256(sha256(convert_to(provider, 'UTF8')) ||
                  sha256(convert_to(event_key, 'UTF8')) || sha256(payload))
$$;
-- +goose StatementEnd

ALTER TABLE mailbox_content ADD COLUMN event_digest bytea;
UPDATE mailbox_content c SET event_digest = mailbox_event_digest(d.provider, d.source_event_key, c.payload)
FROM mailbox_delivery d WHERE d.content_id = c.content_id AND d.kind = 1;
ALTER TABLE mailbox_content ADD CHECK ((event_digest IS NULL) = (payload IS NULL));

-- Repoint deliveries in place, preserving cursor, timestamp and matching
-- subscriptions. Never replace a recipient's bytes on a digest collision.
WITH canonical AS (
    SELECT DISTINCT ON (event_digest) event_digest, content_id, payload
    FROM mailbox_content WHERE event_digest IS NOT NULL
    ORDER BY event_digest, content_id
)
UPDATE mailbox_delivery d SET content_id = keep.content_id
FROM mailbox_content c JOIN canonical keep USING (event_digest)
WHERE d.content_id = c.content_id AND c.content_id <> keep.content_id AND c.payload = keep.payload;

DELETE FROM mailbox_content c
WHERE NOT EXISTS (SELECT FROM mailbox_delivery d WHERE d.content_id = c.content_id);
-- A collision left unmerged above fails this index build and rolls back.
CREATE UNIQUE INDEX mailbox_content_event ON mailbox_content (event_digest) WHERE event_digest IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mailbox_store_content(e mailbox_entry) RETURNS uuid LANGUAGE plpgsql AS $$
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

-- Cascades can drop a whole mailbox. Lock affected content in a consistent
-- order, then take a fresh READ COMMITTED snapshot after waiting for any
-- concurrent append or deletion. Only the last delivery releases the bytes.
DROP TRIGGER mailbox_release ON mailbox_delivery;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mailbox_release_content() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM c.content_id FROM mailbox_content c
    WHERE c.content_id IN (SELECT content_id FROM removed)
    ORDER BY c.content_id FOR UPDATE;
    DELETE FROM mailbox_content c WHERE c.content_id IN (SELECT content_id FROM removed)
        AND NOT EXISTS (SELECT FROM mailbox_delivery d WHERE d.content_id = c.content_id);
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER mailbox_release AFTER DELETE ON mailbox_delivery
    REFERENCING OLD TABLE AS removed FOR EACH STATEMENT EXECUTE FUNCTION mailbox_release_content();
