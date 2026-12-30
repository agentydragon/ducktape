-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM agentplane_app_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('agentplane_app_goose_version', 'agentplane_app_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'agentplane_app v19 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

-- Operator sign-in

CREATE TABLE operator_browser_session (
    id text PRIMARY KEY,
    expires_at timestamptz NOT NULL,
    payload json NOT NULL,
    absolute_expires_at timestamptz NOT NULL,
    operator_issuer text,
    operator_subject text,
    operator_username text,
    access_token text,
    access_token_expires_at timestamptz,
    refresh_token text,
    CONSTRAINT operator_browser_session_operator_whole CHECK (
        (operator_issuer IS NULL) = (operator_subject IS NULL)
        AND (operator_issuer IS NULL) = (operator_username IS NULL)
    ),
    CONSTRAINT operator_browser_session_access_token_whole CHECK (
        (access_token IS NULL) = (access_token_expires_at IS NULL)
    ),
    CONSTRAINT operator_browser_session_refresh_token_with_access_token CHECK (
        refresh_token IS NULL OR access_token IS NOT NULL
    ),
    CONSTRAINT operator_browser_session_tokens_logged_in CHECK (access_token IS NULL OR operator_issuer IS NOT NULL)
);

CREATE INDEX ix_operator_browser_session_expires_at ON operator_browser_session (expires_at);

-- Sessions and authored Threads as an operator sees them

CREATE TABLE session_metadata (
    id uuid CONSTRAINT thread_id_not_null NOT NULL CONSTRAINT thread_pkey PRIMARY KEY,
    name text,
    created_at timestamptz CONSTRAINT thread_created_at_not_null NOT NULL
);

CREATE TABLE operator_thread_state (
    operator_issuer text,
    operator_subject text,
    thread_id uuid,
    seen_change bigint DEFAULT 0 NOT NULL CHECK (seen_change >= 0),
    title text DEFAULT '' NOT NULL,
    title_revision bigint DEFAULT 0 NOT NULL,
    PRIMARY KEY (operator_issuer, operator_subject, thread_id)
);

CREATE TABLE authored_thread_title_revision (
    operator_issuer text,
    operator_subject text,
    thread_id uuid,
    revision bigint,
    title text NOT NULL,
    recorded_at timestamptz DEFAULT now() NOT NULL,
    PRIMARY KEY (operator_issuer, operator_subject, thread_id, revision),
    FOREIGN KEY (operator_issuer, operator_subject, thread_id) REFERENCES operator_thread_state ON DELETE CASCADE
);

-- Notices an operator dismissed

CREATE TABLE session_command_notice_acknowledgement (
    acknowledgement_id bigint GENERATED ALWAYS AS IDENTITY (
        SEQUENCE NAME command_notice_acknowledgement_acknowledgement_id_seq
    )
        CONSTRAINT command_notice_acknowledgement_acknowledgement_id_not_null NOT NULL
        CONSTRAINT command_notice_acknowledgement_pkey PRIMARY KEY,
    session_id uuid CONSTRAINT command_notice_acknowledgement_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT command_notice_acknowledgement_operator_issuer_not_null NOT NULL
        CONSTRAINT command_notice_acknowledgement_operator_issuer_check CHECK (operator_issuer <> ''),
    operator_subject text CONSTRAINT command_notice_acknowledgement_operator_subject_not_null NOT NULL
        CONSTRAINT command_notice_acknowledgement_operator_subject_check CHECK (operator_subject <> ''),
    command_id text CONSTRAINT command_notice_acknowledgement_command_id_not_null NOT NULL
        CONSTRAINT command_notice_acknowledgement_command_id_check CHECK (octet_length(command_id) BETWEEN 1 AND 1024),
    receipt_version bigint CONSTRAINT command_notice_acknowledgement_receipt_version_not_null NOT NULL
        CONSTRAINT command_notice_acknowledgement_receipt_version_check CHECK (receipt_version > 0),
    acknowledged_at timestamptz DEFAULT clock_timestamp()
        CONSTRAINT command_notice_acknowledgement_acknowledged_at_not_null NOT NULL,
    CONSTRAINT command_notice_acknowledgemen_thread_id_operator_issuer_ope_key
        UNIQUE (session_id, operator_issuer, operator_subject, command_id, receipt_version)
);

CREATE INDEX command_notice_acknowledgement_history ON session_command_notice_acknowledgement (
    session_id, operator_issuer, operator_subject, acknowledgement_id DESC
);

CREATE TABLE session_execution_failure_acknowledgement (
    session_id uuid CONSTRAINT execution_failure_acknowledgement_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT execution_failure_acknowledgement_operator_issuer_not_null NOT NULL
        CONSTRAINT execution_failure_acknowledgement_operator_issuer_check CHECK (operator_issuer <> ''),
    operator_subject text CONSTRAINT execution_failure_acknowledgement_operator_subject_not_null NOT NULL
        CONSTRAINT execution_failure_acknowledgement_operator_subject_check CHECK (operator_subject <> ''),
    command_id text CONSTRAINT execution_failure_acknowledgement_command_id_not_null NOT NULL
        CONSTRAINT execution_failure_acknowledgement_command_id_check
            CHECK (octet_length(command_id) BETWEEN 1 AND 1024),
    outcome_cursor bigint CONSTRAINT execution_failure_acknowledgement_outcome_cursor_not_null NOT NULL
        CONSTRAINT execution_failure_acknowledgement_outcome_cursor_check CHECK (outcome_cursor > 0),
    acknowledged_at timestamptz DEFAULT clock_timestamp()
        CONSTRAINT execution_failure_acknowledgement_acknowledged_at_not_null NOT NULL,
    acknowledgement_id bigint GENERATED ALWAYS AS IDENTITY (
        SEQUENCE NAME execution_failure_acknowledgement_acknowledgement_id_seq
    )
        CONSTRAINT execution_failure_acknowledgement_acknowledgement_id_not_null NOT NULL
        CONSTRAINT execution_failure_acknowledgement_acknowledgement_id_key UNIQUE,
    CONSTRAINT execution_failure_acknowledgement_pkey
        PRIMARY KEY (session_id, operator_issuer, operator_subject, command_id, outcome_cursor)
);

CREATE INDEX execution_failure_acknowledgement_history ON session_execution_failure_acknowledgement (
    session_id, operator_issuer, operator_subject, acknowledgement_id DESC
);

-- Drafts. A revision ID is a version 8 UUID: 12 bytes name the composer that wrote it, the last 4 count its revisions.
-- Clearing a body retires the revision into draft_replay. See agentplane/app/README.md#composer-draft-retention.

CREATE TABLE draft_revision (
    target_id uuid CONSTRAINT thread_draft_revision_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT thread_draft_revision_operator_issuer_not_null NOT NULL,
    operator_subject text CONSTRAINT thread_draft_revision_operator_subject_not_null NOT NULL,
    revision_id uuid CONSTRAINT thread_draft_revision_revision_id_not_null NOT NULL,
    body text CHECK (octet_length(body) BETWEEN 1 AND 262144),
    updated_at timestamptz DEFAULT clock_timestamp() CONSTRAINT thread_draft_revision_updated_at_not_null NOT NULL,
    separated boolean DEFAULT false CONSTRAINT thread_draft_revision_separated_not_null NOT NULL,
    PRIMARY KEY (target_id, operator_issuer, operator_subject, revision_id)
);

ALTER TABLE draft_revision ADD CONSTRAINT draft_current_writer
    CHECK (body IS NULL OR get_byte(uuid_send(revision_id), 6) >> 4 = 8) NOT VALID;

CREATE INDEX draft_visible ON draft_revision (target_id, operator_issuer, operator_subject, updated_at DESC)
    WHERE body IS NOT NULL;

CREATE TABLE draft_replay (
    target_id uuid CONSTRAINT thread_draft_replay_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT thread_draft_replay_operator_issuer_not_null NOT NULL,
    operator_subject text CONSTRAINT thread_draft_replay_operator_subject_not_null NOT NULL,
    writer bytea CONSTRAINT thread_draft_replay_writer_not_null NOT NULL,
    retired int8multirange CONSTRAINT thread_draft_replay_retired_not_null NOT NULL,
    separated int8multirange CONSTRAINT thread_draft_replay_separated_not_null NOT NULL,
    PRIMARY KEY (target_id, operator_issuer, operator_subject, writer)
);

-- +goose StatementBegin
CREATE FUNCTION draft_ordinal(revision uuid) RETURNS bigint
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN ('x' || right(revision::text, 8))::bit(32)::bigint;
-- +goose StatementEnd

-- Whether a retired revision was separated; NULL if it is not retired.
-- +goose StatementBegin
CREATE FUNCTION draft_replay(uuid, text, text, uuid) RETURNS boolean
    LANGUAGE sql STABLE STRICT
    RETURN (
        SELECT separated @> draft_ordinal($4) FROM draft_replay
        WHERE target_id = $1 AND operator_issuer = $2 AND operator_subject = $3
            AND writer = substring(uuid_send($4) FROM 1 FOR 12) AND retired @> draft_ordinal($4)
    );
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION lock_draft_writer() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('draft-writer/' || left(NEW.revision_id::text, 28), 0));
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER draft_writer_lock
    BEFORE INSERT ON draft_revision
    FOR EACH ROW WHEN (get_byte(uuid_send(NEW.revision_id), 6) >> 4 = 8)
    EXECUTE FUNCTION lock_draft_writer();

-- +goose StatementBegin
CREATE FUNCTION compact_draft_revision() RETURNS trigger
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

CREATE TRIGGER draft_replay_guard
    AFTER INSERT ON draft_revision
    FOR EACH ROW WHEN (get_byte(uuid_send(NEW.revision_id), 6) >> 4 = 8)
    EXECUTE FUNCTION compact_draft_revision();
CREATE TRIGGER draft_compaction
    AFTER UPDATE OF body ON draft_revision
    FOR EACH ROW WHEN (NEW.body IS NULL)
    EXECUTE FUNCTION compact_draft_revision();
