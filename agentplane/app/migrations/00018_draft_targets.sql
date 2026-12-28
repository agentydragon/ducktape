-- +goose Up
-- Both Sessions and authored Threads are draft targets. Older Apps continue
-- to write through simple views with the same unique indexes and triggers.
ALTER TABLE thread_draft_revision RENAME TO draft_revision;
ALTER TABLE draft_revision RENAME COLUMN thread_id TO target_id;
ALTER TABLE draft_revision RENAME CONSTRAINT thread_draft_revision_pkey TO draft_revision_pkey;
ALTER TABLE draft_revision RENAME CONSTRAINT thread_draft_revision_body_check TO draft_revision_body_check;
ALTER INDEX thread_draft_visible RENAME TO draft_visible;
ALTER TABLE thread_draft_replay RENAME TO draft_replay;
ALTER TABLE draft_replay RENAME COLUMN thread_id TO target_id;
ALTER TABLE draft_replay RENAME CONSTRAINT thread_draft_replay_pkey TO draft_replay_pkey;

CREATE VIEW thread_draft_revision AS
SELECT target_id AS thread_id, operator_issuer, operator_subject, revision_id, body, updated_at, separated
FROM draft_revision;
CREATE VIEW thread_draft_replay AS
SELECT target_id AS thread_id, operator_issuer, operator_subject, writer, retired, separated
FROM draft_replay;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.compact_draft_revision() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    span int8multirange;
BEGIN
    IF TG_OP = 'INSERT' THEN
        -- Check AFTER the unique index arbitrates concurrent inserts/deletes.
        -- A stale or old writer that missed the retirement must roll back before
        -- it can change another draft. Its next retry reads the compacted result.
        IF draft_replay(NEW.target_id, NEW.operator_issuer, NEW.operator_subject, NEW.revision_id) IS NOT NULL THEN
            RAISE EXCEPTION 'draft revision already retired' USING ERRCODE = 'unique_violation';
        END IF;
        RETURN NULL;
    END IF;

    span := int8multirange(int8range(draft_ordinal(NEW.revision_id), draft_ordinal(NEW.revision_id), '[]'));
    INSERT INTO draft_replay AS r (target_id, operator_issuer, operator_subject, writer, retired, separated)
    VALUES (NEW.target_id, NEW.operator_issuer, NEW.operator_subject, substring(uuid_send(NEW.revision_id) FOR 12),
            span, CASE WHEN NEW.separated THEN span ELSE '{}'::int8multirange END)
    ON CONFLICT (target_id, operator_issuer, operator_subject, writer) DO UPDATE
        SET retired = r.retired + excluded.retired, separated = r.separated + excluded.separated;
    DELETE FROM draft_revision
    WHERE target_id = NEW.target_id AND operator_issuer = NEW.operator_issuer
      AND operator_subject = NEW.operator_subject AND revision_id = NEW.revision_id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP VIEW thread_draft_revision;
DROP VIEW thread_draft_replay;
ALTER TABLE draft_replay RENAME CONSTRAINT draft_replay_pkey TO thread_draft_replay_pkey;
ALTER TABLE draft_replay RENAME COLUMN target_id TO thread_id;
ALTER TABLE draft_replay RENAME TO thread_draft_replay;
ALTER INDEX draft_visible RENAME TO thread_draft_visible;
ALTER TABLE draft_revision RENAME CONSTRAINT draft_revision_body_check TO thread_draft_revision_body_check;
ALTER TABLE draft_revision RENAME CONSTRAINT draft_revision_pkey TO thread_draft_revision_pkey;
ALTER TABLE draft_revision RENAME COLUMN target_id TO thread_id;
ALTER TABLE draft_revision RENAME TO thread_draft_revision;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.compact_draft_revision() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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
