-- +goose Up
-- UUIDv8 revisions use the last 32 bits as a counter. Adjacent retirements from
-- one composer collapse into one range. Gaps (including live siblings) stay gaps.
CREATE TABLE thread_draft_replay (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    writer bytea NOT NULL,
    retired int8multirange NOT NULL,
    separated int8multirange NOT NULL,
    PRIMARY KEY (thread_id, operator_issuer, operator_subject, writer)
);

CREATE FUNCTION draft_ordinal(revision uuid) RETURNS bigint
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
RETURN ('x' || right(revision::text, 8))::bit(32)::bigint;

-- NULL means this revision hasn't been compacted. A replay returns its original
-- fork decision, even after the successor has itself been retired.
CREATE FUNCTION draft_replay(uuid, text, text, uuid) RETURNS boolean
LANGUAGE sql STABLE STRICT
RETURN (
    SELECT separated @> draft_ordinal($4)
    FROM thread_draft_replay
    WHERE thread_id = $1 AND operator_issuer = $2 AND operator_subject = $3
      AND writer = substring(uuid_send($4) FOR 12) AND retired @> draft_ordinal($4)
);

-- Keep this in the database throughout mixed-version writes. A prior App binary
-- can retire a new draft when a tab opens it or drains a sibling's pending edits.
-- +goose StatementBegin
CREATE FUNCTION compact_draft_revision() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    span int8multirange;
BEGIN
    IF TG_OP = 'INSERT' THEN
        -- Check AFTER the unique index arbitrates concurrent inserts/deletes.
        -- A stale or old writer that missed the retirement must roll back before
        -- it can change another draft. Its next retry reads the compacted result.
        IF draft_replay(NEW.thread_id, NEW.operator_issuer, NEW.operator_subject, NEW.revision_id) IS NOT NULL THEN
            RAISE EXCEPTION 'draft revision already retired' USING ERRCODE = 'unique_violation';
        END IF;
        RETURN NULL;
    END IF;

    span := int8multirange(int8range(draft_ordinal(NEW.revision_id), draft_ordinal(NEW.revision_id), '[]'));
    INSERT INTO thread_draft_replay AS r (thread_id, operator_issuer, operator_subject, writer, retired, separated)
    VALUES (NEW.thread_id, NEW.operator_issuer, NEW.operator_subject, substring(uuid_send(NEW.revision_id) FOR 12),
            span, CASE WHEN NEW.separated THEN span ELSE '{}'::int8multirange END)
    ON CONFLICT (thread_id, operator_issuer, operator_subject, writer) DO UPDATE
        SET retired = r.retired + excluded.retired, separated = r.separated + excluded.separated;
    DELETE FROM thread_draft_revision
    WHERE thread_id = NEW.thread_id AND operator_issuer = NEW.operator_issuer
      AND operator_subject = NEW.operator_subject AND revision_id = NEW.revision_id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER draft_replay_guard AFTER INSERT ON thread_draft_revision
FOR EACH ROW WHEN (get_byte(uuid_send(NEW.revision_id), 6) >> 4 = 8)
EXECUTE FUNCTION compact_draft_revision();

CREATE TRIGGER draft_compaction AFTER UPDATE OF body ON thread_draft_revision
FOR EACH ROW WHEN (NEW.body IS NULL AND OLD.body IS NOT NULL AND get_byte(uuid_send(NEW.revision_id), 6) >> 4 = 8)
EXECUTE FUNCTION compact_draft_revision();
