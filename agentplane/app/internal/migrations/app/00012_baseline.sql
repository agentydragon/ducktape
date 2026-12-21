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
        RAISE EXCEPTION 'agentplane_app v12 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

-- +goose StatementBegin
CREATE FUNCTION public.compact_draft_revision() RETURNS trigger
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

-- +goose StatementBegin
CREATE FUNCTION public.draft_ordinal(revision uuid) RETURNS bigint
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN ((('x'::text || "right"((revision)::text, 8)))::bit(32))::bigint;
-- +goose StatementEnd

CREATE TABLE public.thread_draft_replay (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    writer bytea NOT NULL,
    retired int8multirange NOT NULL,
    separated int8multirange NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION public.draft_replay(uuid, text, text, uuid) RETURNS boolean
    LANGUAGE sql STABLE STRICT
    RETURN (SELECT (thread_draft_replay.separated @> public.draft_ordinal($4)) FROM public.thread_draft_replay WHERE ((thread_draft_replay.thread_id = $1) AND (thread_draft_replay.operator_issuer = $2) AND (thread_draft_replay.operator_subject = $3) AND (thread_draft_replay.writer = SUBSTRING(uuid_send($4) FROM 1 FOR 12)) AND (thread_draft_replay.retired @> public.draft_ordinal($4))));
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.guard_legacy_draft_replay() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF legacy_draft_replay(NEW.thread_id, NEW.operator_issuer, NEW.operator_subject, NEW.revision_id) IS NOT NULL THEN
        -- The old and new App both check rows affected before retiring a parent.
        RETURN NULL;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TABLE public.thread_draft_legacy_replay (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    revisions uuid[] NOT NULL,
    separated boolean[] NOT NULL,
    first_revision uuid GENERATED ALWAYS AS (revisions[1]) STORED NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION public.legacy_draft_replay(uuid, text, text, uuid) RETURNS boolean
    LANGUAGE sql STABLE STRICT
    RETURN (SELECT thread_draft_legacy_replay.separated[array_position(thread_draft_legacy_replay.revisions, $4)] AS separated FROM public.thread_draft_legacy_replay WHERE ((thread_draft_legacy_replay.thread_id = $1) AND (thread_draft_legacy_replay.operator_issuer = $2) AND (thread_draft_legacy_replay.operator_subject = $3) AND (thread_draft_legacy_replay.first_revision <= $4)) ORDER BY thread_draft_legacy_replay.first_revision DESC LIMIT 1);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.lock_draft_writer() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('draft-writer/' || left(NEW.revision_id::text, 28), 0));
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TABLE public.command_notice_acknowledgement (
    acknowledgement_id bigint NOT NULL,
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    command_id text NOT NULL,
    receipt_version bigint NOT NULL,
    acknowledged_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT command_notice_acknowledgement_command_id_check CHECK (((octet_length(command_id) >= 1) AND (octet_length(command_id) <= 1024))),
    CONSTRAINT command_notice_acknowledgement_operator_issuer_check CHECK ((operator_issuer <> ''::text)),
    CONSTRAINT command_notice_acknowledgement_operator_subject_check CHECK ((operator_subject <> ''::text)),
    CONSTRAINT command_notice_acknowledgement_receipt_version_check CHECK ((receipt_version > 0))
);

ALTER TABLE public.command_notice_acknowledgement ALTER COLUMN acknowledgement_id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.command_notice_acknowledgement_acknowledgement_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.execution_failure_acknowledgement (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    command_id text NOT NULL,
    outcome_cursor bigint NOT NULL,
    acknowledged_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    acknowledgement_id bigint NOT NULL,
    CONSTRAINT execution_failure_acknowledgement_command_id_check CHECK (((octet_length(command_id) >= 1) AND (octet_length(command_id) <= 1024))),
    CONSTRAINT execution_failure_acknowledgement_operator_issuer_check CHECK ((operator_issuer <> ''::text)),
    CONSTRAINT execution_failure_acknowledgement_operator_subject_check CHECK ((operator_subject <> ''::text)),
    CONSTRAINT execution_failure_acknowledgement_outcome_cursor_check CHECK ((outcome_cursor > 0))
);

ALTER TABLE public.execution_failure_acknowledgement ALTER COLUMN acknowledgement_id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.execution_failure_acknowledgement_acknowledgement_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.operator_browser_session (
    id text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    payload json NOT NULL,
    absolute_expires_at timestamp with time zone NOT NULL,
    operator_issuer text,
    operator_subject text,
    operator_username text,
    access_token text,
    access_token_expires_at timestamp with time zone,
    refresh_token text,
    CONSTRAINT operator_browser_session_access_token_whole CHECK (((access_token IS NULL) = (access_token_expires_at IS NULL))),
    CONSTRAINT operator_browser_session_operator_whole CHECK ((((operator_issuer IS NULL) = (operator_subject IS NULL)) AND ((operator_issuer IS NULL) = (operator_username IS NULL)))),
    CONSTRAINT operator_browser_session_refresh_token_with_access_token CHECK (((refresh_token IS NULL) OR (access_token IS NOT NULL))),
    CONSTRAINT operator_browser_session_tokens_logged_in CHECK (((access_token IS NULL) OR (operator_issuer IS NOT NULL)))
);

CREATE TABLE public.thread (
    id uuid NOT NULL,
    name text,
    created_at timestamp with time zone NOT NULL
);

CREATE TABLE public.thread_draft_revision (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    revision_id uuid NOT NULL,
    body text,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    separated boolean DEFAULT false NOT NULL,
    CONSTRAINT thread_draft_revision_body_check CHECK (((octet_length(body) >= 1) AND (octet_length(body) <= 262144)))
);

ALTER TABLE ONLY public.command_notice_acknowledgement
    ADD CONSTRAINT command_notice_acknowledgemen_thread_id_operator_issuer_ope_key UNIQUE (thread_id, operator_issuer, operator_subject, command_id, receipt_version);

ALTER TABLE ONLY public.command_notice_acknowledgement
    ADD CONSTRAINT command_notice_acknowledgement_pkey PRIMARY KEY (acknowledgement_id);

ALTER TABLE ONLY public.execution_failure_acknowledgement
    ADD CONSTRAINT execution_failure_acknowledgement_acknowledgement_id_key UNIQUE (acknowledgement_id);

ALTER TABLE ONLY public.execution_failure_acknowledgement
    ADD CONSTRAINT execution_failure_acknowledgement_pkey PRIMARY KEY (thread_id, operator_issuer, operator_subject, command_id, outcome_cursor);

ALTER TABLE ONLY public.operator_browser_session
    ADD CONSTRAINT operator_browser_session_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.thread_draft_legacy_replay
    ADD CONSTRAINT thread_draft_legacy_replay_pkey PRIMARY KEY (thread_id, operator_issuer, operator_subject, first_revision);

ALTER TABLE ONLY public.thread_draft_replay
    ADD CONSTRAINT thread_draft_replay_pkey PRIMARY KEY (thread_id, operator_issuer, operator_subject, writer);

ALTER TABLE ONLY public.thread_draft_revision
    ADD CONSTRAINT thread_draft_revision_pkey PRIMARY KEY (thread_id, operator_issuer, operator_subject, revision_id);

ALTER TABLE ONLY public.thread
    ADD CONSTRAINT thread_pkey PRIMARY KEY (id);

CREATE INDEX command_notice_acknowledgement_history ON public.command_notice_acknowledgement USING btree (thread_id, operator_issuer, operator_subject, acknowledgement_id DESC);

CREATE INDEX execution_failure_acknowledgement_history ON public.execution_failure_acknowledgement USING btree (thread_id, operator_issuer, operator_subject, acknowledgement_id DESC);

CREATE INDEX ix_operator_browser_session_expires_at ON public.operator_browser_session USING btree (expires_at);

CREATE INDEX thread_draft_visible ON public.thread_draft_revision USING btree (thread_id, operator_issuer, operator_subject, updated_at DESC) WHERE (body IS NOT NULL);

CREATE TRIGGER draft_compaction AFTER UPDATE OF body ON public.thread_draft_revision FOR EACH ROW WHEN (((new.body IS NULL) AND (old.body IS NOT NULL) AND ((get_byte(uuid_send(new.revision_id), 6) >> 4) = 8))) EXECUTE FUNCTION public.compact_draft_revision();

CREATE TRIGGER draft_replay_guard AFTER INSERT ON public.thread_draft_revision FOR EACH ROW WHEN (((get_byte(uuid_send(new.revision_id), 6) >> 4) = 8)) EXECUTE FUNCTION public.compact_draft_revision();

CREATE TRIGGER draft_writer_lock BEFORE INSERT ON public.thread_draft_revision FOR EACH ROW WHEN (((get_byte(uuid_send(new.revision_id), 6) >> 4) = 8)) EXECUTE FUNCTION public.lock_draft_writer();

CREATE TRIGGER legacy_draft_replay_guard BEFORE INSERT ON public.thread_draft_revision FOR EACH ROW WHEN (((get_byte(uuid_send(new.revision_id), 6) >> 4) = 4)) EXECUTE FUNCTION public.guard_legacy_draft_replay();
