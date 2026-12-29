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

-- +goose StatementBegin
CREATE FUNCTION public.draft_ordinal(revision uuid) RETURNS bigint
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN ((('x'::text || "right"((revision)::text, 8)))::bit(32))::bigint;
-- +goose StatementEnd

CREATE TABLE public.draft_replay (
    target_id uuid CONSTRAINT thread_draft_replay_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT thread_draft_replay_operator_issuer_not_null NOT NULL,
    operator_subject text CONSTRAINT thread_draft_replay_operator_subject_not_null NOT NULL,
    writer bytea CONSTRAINT thread_draft_replay_writer_not_null NOT NULL,
    retired int8multirange CONSTRAINT thread_draft_replay_retired_not_null NOT NULL,
    separated int8multirange CONSTRAINT thread_draft_replay_separated_not_null NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION public.draft_replay(uuid, text, text, uuid) RETURNS boolean
    LANGUAGE sql STABLE STRICT
    RETURN (SELECT (draft_replay.separated @> public.draft_ordinal($4)) FROM public.draft_replay WHERE ((draft_replay.target_id = $1) AND (draft_replay.operator_issuer = $2) AND (draft_replay.operator_subject = $3) AND (draft_replay.writer = SUBSTRING(uuid_send($4) FROM 1 FOR 12)) AND (draft_replay.retired @> public.draft_ordinal($4))));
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

CREATE TABLE public.authored_thread_title_revision (
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    thread_id uuid NOT NULL,
    revision bigint NOT NULL,
    title text NOT NULL,
    recorded_at timestamptz DEFAULT now() NOT NULL
);

CREATE TABLE public.session_command_notice_acknowledgement (
    acknowledgement_id bigint CONSTRAINT command_notice_acknowledgement_acknowledgement_id_not_null NOT NULL,
    session_id uuid CONSTRAINT command_notice_acknowledgement_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT command_notice_acknowledgement_operator_issuer_not_null NOT NULL,
    operator_subject text CONSTRAINT command_notice_acknowledgement_operator_subject_not_null NOT NULL,
    command_id text CONSTRAINT command_notice_acknowledgement_command_id_not_null NOT NULL,
    receipt_version bigint CONSTRAINT command_notice_acknowledgement_receipt_version_not_null NOT NULL,
    acknowledged_at timestamp with time zone DEFAULT clock_timestamp() CONSTRAINT command_notice_acknowledgement_acknowledged_at_not_null NOT NULL,
    CONSTRAINT command_notice_acknowledgement_command_id_check CHECK (((octet_length(command_id) >= 1) AND (octet_length(command_id) <= 1024))),
    CONSTRAINT command_notice_acknowledgement_operator_issuer_check CHECK ((operator_issuer <> ''::text)),
    CONSTRAINT command_notice_acknowledgement_operator_subject_check CHECK ((operator_subject <> ''::text)),
    CONSTRAINT command_notice_acknowledgement_receipt_version_check CHECK ((receipt_version > 0))
);

ALTER TABLE public.session_command_notice_acknowledgement ALTER COLUMN acknowledgement_id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.command_notice_acknowledgement_acknowledgement_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.draft_revision (
    target_id uuid CONSTRAINT thread_draft_revision_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT thread_draft_revision_operator_issuer_not_null NOT NULL,
    operator_subject text CONSTRAINT thread_draft_revision_operator_subject_not_null NOT NULL,
    revision_id uuid CONSTRAINT thread_draft_revision_revision_id_not_null NOT NULL,
    body text,
    updated_at timestamp with time zone DEFAULT clock_timestamp() CONSTRAINT thread_draft_revision_updated_at_not_null NOT NULL,
    separated boolean DEFAULT false CONSTRAINT thread_draft_revision_separated_not_null NOT NULL,
    CONSTRAINT draft_revision_body_check CHECK (((octet_length(body) >= 1) AND (octet_length(body) <= 262144)))
);

CREATE TABLE public.session_execution_failure_acknowledgement (
    session_id uuid CONSTRAINT execution_failure_acknowledgement_thread_id_not_null NOT NULL,
    operator_issuer text CONSTRAINT execution_failure_acknowledgement_operator_issuer_not_null NOT NULL,
    operator_subject text CONSTRAINT execution_failure_acknowledgement_operator_subject_not_null NOT NULL,
    command_id text CONSTRAINT execution_failure_acknowledgement_command_id_not_null NOT NULL,
    outcome_cursor bigint CONSTRAINT execution_failure_acknowledgement_outcome_cursor_not_null NOT NULL,
    acknowledged_at timestamp with time zone DEFAULT clock_timestamp() CONSTRAINT execution_failure_acknowledgement_acknowledged_at_not_null NOT NULL,
    acknowledgement_id bigint CONSTRAINT execution_failure_acknowledgement_acknowledgement_id_not_null NOT NULL,
    CONSTRAINT execution_failure_acknowledgement_command_id_check CHECK (((octet_length(command_id) >= 1) AND (octet_length(command_id) <= 1024))),
    CONSTRAINT execution_failure_acknowledgement_operator_issuer_check CHECK ((operator_issuer <> ''::text)),
    CONSTRAINT execution_failure_acknowledgement_operator_subject_check CHECK ((operator_subject <> ''::text)),
    CONSTRAINT execution_failure_acknowledgement_outcome_cursor_check CHECK ((outcome_cursor > 0))
);

ALTER TABLE public.session_execution_failure_acknowledgement ALTER COLUMN acknowledgement_id ADD GENERATED ALWAYS AS IDENTITY (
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

CREATE TABLE public.operator_thread_state (
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    thread_id uuid NOT NULL,
    seen_change bigint DEFAULT 0 NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    title_revision bigint DEFAULT 0 NOT NULL,
    CONSTRAINT operator_thread_state_seen_change_check CHECK ((seen_change >= 0))
);

CREATE TABLE public.session_metadata (
    id uuid CONSTRAINT thread_id_not_null NOT NULL,
    name text,
    created_at timestamp with time zone CONSTRAINT thread_created_at_not_null NOT NULL
);

ALTER TABLE ONLY public.authored_thread_title_revision
    ADD CONSTRAINT authored_thread_title_revision_pkey PRIMARY KEY (operator_issuer, operator_subject, thread_id, revision);

ALTER TABLE ONLY public.session_command_notice_acknowledgement
    ADD CONSTRAINT command_notice_acknowledgemen_thread_id_operator_issuer_ope_key UNIQUE (session_id, operator_issuer, operator_subject, command_id, receipt_version);

ALTER TABLE ONLY public.session_command_notice_acknowledgement
    ADD CONSTRAINT command_notice_acknowledgement_pkey PRIMARY KEY (acknowledgement_id);

ALTER TABLE public.draft_revision
    ADD CONSTRAINT draft_current_writer CHECK (((body IS NULL) OR ((get_byte(uuid_send(revision_id), 6) >> 4) = 8))) NOT VALID;

ALTER TABLE ONLY public.draft_replay
    ADD CONSTRAINT draft_replay_pkey PRIMARY KEY (target_id, operator_issuer, operator_subject, writer);

ALTER TABLE ONLY public.draft_revision
    ADD CONSTRAINT draft_revision_pkey PRIMARY KEY (target_id, operator_issuer, operator_subject, revision_id);

ALTER TABLE ONLY public.session_execution_failure_acknowledgement
    ADD CONSTRAINT execution_failure_acknowledgement_acknowledgement_id_key UNIQUE (acknowledgement_id);

ALTER TABLE ONLY public.session_execution_failure_acknowledgement
    ADD CONSTRAINT execution_failure_acknowledgement_pkey PRIMARY KEY (session_id, operator_issuer, operator_subject, command_id, outcome_cursor);

ALTER TABLE ONLY public.operator_browser_session
    ADD CONSTRAINT operator_browser_session_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.operator_thread_state
    ADD CONSTRAINT operator_thread_state_pkey PRIMARY KEY (operator_issuer, operator_subject, thread_id);

ALTER TABLE ONLY public.session_metadata
    ADD CONSTRAINT thread_pkey PRIMARY KEY (id);

CREATE INDEX command_notice_acknowledgement_history ON public.session_command_notice_acknowledgement USING btree (session_id, operator_issuer, operator_subject, acknowledgement_id DESC);

CREATE INDEX draft_visible ON public.draft_revision USING btree (target_id, operator_issuer, operator_subject, updated_at DESC) WHERE (body IS NOT NULL);

CREATE INDEX execution_failure_acknowledgement_history ON public.session_execution_failure_acknowledgement USING btree (session_id, operator_issuer, operator_subject, acknowledgement_id DESC);

CREATE INDEX ix_operator_browser_session_expires_at ON public.operator_browser_session USING btree (expires_at);

CREATE TRIGGER draft_compaction AFTER UPDATE OF body ON public.draft_revision FOR EACH ROW WHEN ((new.body IS NULL)) EXECUTE FUNCTION public.compact_draft_revision();

CREATE TRIGGER draft_replay_guard AFTER INSERT ON public.draft_revision FOR EACH ROW WHEN (((get_byte(uuid_send(new.revision_id), 6) >> 4) = 8)) EXECUTE FUNCTION public.compact_draft_revision();

CREATE TRIGGER draft_writer_lock BEFORE INSERT ON public.draft_revision FOR EACH ROW WHEN (((get_byte(uuid_send(new.revision_id), 6) >> 4) = 8)) EXECUTE FUNCTION public.lock_draft_writer();

ALTER TABLE ONLY public.authored_thread_title_revision
    ADD CONSTRAINT authored_thread_title_revisio_operator_issuer_operator_sub_fkey FOREIGN KEY (operator_issuer, operator_subject, thread_id) REFERENCES public.operator_thread_state(operator_issuer, operator_subject, thread_id) ON DELETE CASCADE;
