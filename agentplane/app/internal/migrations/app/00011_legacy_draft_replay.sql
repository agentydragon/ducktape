-- +goose Up
-- UUIDv4 has no writer or sequence number. Keep exact membership and the
-- original fork answer in immutable, sorted blocks of at most 64 revisions.
CREATE TABLE thread_draft_legacy_replay (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    revisions uuid[] NOT NULL,
    separated boolean[] NOT NULL,
    first_revision uuid GENERATED ALWAYS AS (revisions[1]) STORED,
    PRIMARY KEY (thread_id, operator_issuer, operator_subject, first_revision)
);

-- One backwards index seek and one bounded array search. An unseen revision,
-- including a gap between known IDs, returns NULL.
CREATE FUNCTION legacy_draft_replay(uuid, text, text, uuid) RETURNS boolean
LANGUAGE sql STABLE STRICT
RETURN (
    SELECT separated[array_position(revisions, $4)]
    FROM thread_draft_legacy_replay
    WHERE thread_id = $1 AND operator_issuer = $2 AND operator_subject = $3 AND first_revision <= $4
    ORDER BY first_revision DESC LIMIT 1
);

-- +goose StatementBegin
CREATE FUNCTION guard_legacy_draft_replay() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF legacy_draft_replay(NEW.thread_id, NEW.operator_issuer, NEW.operator_subject, NEW.revision_id) IS NOT NULL THEN
        -- The old and new App both check rows affected before retiring a parent.
        RETURN NULL;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- CREATE TRIGGER holds SHARE ROW EXCLUSIVE until commit. Drain old writers
-- before moving any rows and guard inserts before allowing writers back in.
CREATE TRIGGER legacy_draft_replay_guard BEFORE INSERT ON thread_draft_revision
FOR EACH ROW WHEN (get_byte(uuid_send(NEW.revision_id), 6) >> 4 = 4)
EXECUTE FUNCTION guard_legacy_draft_replay();

WITH retired AS (
    DELETE FROM thread_draft_revision
    WHERE body IS NULL AND get_byte(uuid_send(revision_id), 6) >> 4 = 4
    RETURNING thread_id, operator_issuer, operator_subject, revision_id, separated
), numbered AS (
    SELECT *, (row_number() OVER (
        PARTITION BY thread_id, operator_issuer, operator_subject ORDER BY revision_id
    ) - 1) / 64 AS block
    FROM retired
)
INSERT INTO thread_draft_legacy_replay
    (thread_id, operator_issuer, operator_subject, revisions, separated)
SELECT thread_id, operator_issuer, operator_subject,
       array_agg(revision_id ORDER BY revision_id), array_agg(separated ORDER BY revision_id)
FROM numbered
GROUP BY thread_id, operator_issuer, operator_subject, block;
