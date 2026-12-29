-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM history_service_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('history_service_goose_version', 'history_service_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'history_service v53 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

-- +goose StatementBegin
CREATE FUNCTION public.assign_removed_range_position() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        PERFORM FROM session_history WHERE id = NEW.session_id FOR UPDATE;
        NEW.position := COALESCE(
            (SELECT max(position) FROM session_event_removed_range WHERE session_id = NEW.session_id), 0) + 1;
        RETURN NEW;
    END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.guard_protected_history_range() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    protected bigint;
BEGIN
    SELECT protected_through INTO STRICT protected FROM session_history
        WHERE id = NEW.session_id FOR UPDATE;
    IF NEW.first_cursor <= protected THEN
        RAISE EXCEPTION 'range starts at % inside protected History prefix through %', NEW.first_cursor, protected;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.mark_session_fold_pending() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
        BEGIN
            INSERT INTO session_fold_pending (session_id, version)
                VALUES (NEW.id, nextval('session_fold_pending_version'))
                ON CONFLICT (session_id) DO UPDATE SET version = EXCLUDED.version;
            RETURN NULL;
        END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.session_event_block_set_metadata() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    DECLARE
        prefix bytea := substring(NEW.payload FROM 1 FOR 8);
    BEGIN
        IF octet_length(prefix) = 8 AND substring(prefix FROM 1 FOR 4) = decode('41504201', 'hex') THEN
            NEW.block_format := 'apb_v1';
            NEW.uncompressed_bytes := (get_byte(prefix, 4)::bigint << 24) + (get_byte(prefix, 5) << 16)
                                    + (get_byte(prefix, 6) << 8) + get_byte(prefix, 7);
        ELSE
            RAISE EXCEPTION 'expected APB v1 event block' USING ERRCODE = '23514';
        END IF;
        RETURN NEW;
    END $$;
-- +goose StatementEnd

CREATE TABLE public.history_service_background_migration (
    name text NOT NULL,
    cursor json,
    pass integer DEFAULT 1 NOT NULL,
    rows_done bigint DEFAULT 0 NOT NULL,
    pass_skipped bigint DEFAULT 0 NOT NULL,
    finished_at timestamptz,
    last_error text,
    holder uuid,
    lease_until timestamptz,
    generation bigint DEFAULT 0 NOT NULL,
    CONSTRAINT history_service_background_migration_pass_check CHECK ((pass > 0)),
    CONSTRAINT history_service_background_migration_pass_skipped_check CHECK ((pass_skipped >= 0)),
    CONSTRAINT history_service_background_migration_rows_done_check CHECK ((rows_done >= 0))
);

CREATE TABLE public.history_store (
    singleton boolean DEFAULT true NOT NULL,
    store_id uuid DEFAULT gen_random_uuid() NOT NULL,
    CONSTRAINT history_store_singleton_check CHECK (singleton)
);

CREATE TABLE public.session_event (
    session_id uuid NOT NULL,
    cursor bigint NOT NULL,
    payload bytea NOT NULL,
    kind integer NOT NULL,
    compactable boolean DEFAULT false NOT NULL
);

CREATE TABLE public.session_event_block (
    session_id uuid NOT NULL,
    first_cursor bigint NOT NULL,
    last_cursor bigint NOT NULL,
    kind integer NOT NULL,
    cursors bigint[] NOT NULL,
    sizes integer[] NOT NULL,
    payload bytea NOT NULL,
    block_format text,
    uncompressed_bytes bigint,
    CONSTRAINT session_event_block_check CHECK (((first_cursor > 0) AND (last_cursor >= first_cursor))),
    CONSTRAINT session_event_block_check1 CHECK ((cardinality(cursors) = cardinality(sizes))),
    CONSTRAINT session_event_block_check2 CHECK (((cursors[1] = first_cursor) AND (cursors[cardinality(cursors)] = last_cursor))),
    CONSTRAINT session_event_block_cursors_check CHECK (((cardinality(cursors) >= 1) AND (cardinality(cursors) <= 256)))
);

CREATE TABLE public.session_event_removed_range (
    session_id uuid NOT NULL,
    first_cursor bigint NOT NULL,
    last_cursor bigint NOT NULL,
    "position" bigint NOT NULL,
    CONSTRAINT removed_range_ordered CHECK ((first_cursor <= last_cursor))
);

CREATE TABLE public.session_event_settled_range (
    session_id uuid NOT NULL,
    first_cursor bigint NOT NULL,
    last_cursor bigint NOT NULL,
    completion_cursor bigint NOT NULL,
    CONSTRAINT settled_range_ordered CHECK ((first_cursor <= last_cursor))
);

CREATE TABLE public.session_event_settlement (
    session_id uuid NOT NULL,
    completion_cursor bigint NOT NULL,
    payload bytea NOT NULL
);

CREATE TABLE public.session_fold_pending (
    session_id uuid NOT NULL,
    version bigint NOT NULL
);

CREATE SEQUENCE public.session_fold_pending_version
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE public.session_history (
    id uuid NOT NULL,
    source_id character varying,
    last_cursor bigint NOT NULL,
    feed_state bytea,
    writer_namespace character varying,
    writer_name character varying,
    writer_uid character varying,
    writer_identity_name character varying,
    writer_identity_uid character varying,
    recorded_position bigint NOT NULL,
    execution_principal_namespace character varying,
    execution_principal_name character varying,
    execution_principal_uid character varying,
    execution_identity_name character varying,
    execution_identity_uid character varying,
    writer_service_uri character varying,
    protected_through bigint DEFAULT 0 NOT NULL,
    environment_name character varying,
    environment_uid character varying,
    exporter_generation bigint DEFAULT 0 NOT NULL,
    CONSTRAINT history_execution_identity_complete CHECK ((num_nulls(execution_identity_name, execution_identity_uid) = ANY (ARRAY[0, 2]))),
    CONSTRAINT history_execution_principal_complete CHECK ((num_nulls(execution_principal_namespace, execution_principal_name, execution_principal_uid) = ANY (ARRAY[0, 3]))),
    CONSTRAINT history_last_cursor_nonnegative CHECK ((last_cursor >= 0)),
    CONSTRAINT history_protected_prefix CHECK (((protected_through >= 0) AND (protected_through <= last_cursor))),
    CONSTRAINT history_writer_complete CHECK ((num_nulls(writer_namespace, writer_name, writer_uid) = ANY (ARRAY[0, 3]))),
    CONSTRAINT history_writer_identity_complete CHECK ((num_nulls(writer_identity_name, writer_identity_uid) = ANY (ARRAY[0, 2]))),
    CONSTRAINT history_writer_one_kind CHECK ((num_nonnulls(writer_uid, writer_identity_uid, writer_service_uri) <= 1)),
    CONSTRAINT history_writer_service_uri_valid CHECK (((writer_service_uri IS NULL) OR ((writer_service_uri)::text ~~ 'spiffe://agentplane/%'::text))),
    CONSTRAINT session_history_exporter_generation_check CHECK ((exporter_generation >= 0))
);

ALTER TABLE public.session_history ALTER COLUMN recorded_position ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.session_history_recorded_position_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.session_history_summary (
    session_id uuid CONSTRAINT thread_history_summary_thread_id_not_null NOT NULL,
    last_event_at timestamp with time zone,
    last_turn_status bigint,
    last_model_activity_at timestamp with time zone,
    first_event_at timestamp with time zone,
    idle_since timestamp with time zone,
    "end" json,
    attached bytea
);

CREATE TABLE public.session_projection_lease (
    session_id uuid NOT NULL,
    token uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL
);

CREATE TABLE public.session_view_checkpoint (
    session_id uuid CONSTRAINT thread_checkpoint_thread_id_not_null NOT NULL,
    source_id text,
    projection_epoch text CONSTRAINT thread_checkpoint_projection_epoch_not_null NOT NULL,
    through_cursor bigint CONSTRAINT thread_checkpoint_through_cursor_not_null NOT NULL,
    CONSTRAINT thread_checkpoint_source_prefix CHECK (((source_id IS NOT NULL) OR (through_cursor = 0)))
);

CREATE TABLE public.session_view_entity (
    session_id uuid CONSTRAINT thread_entity_thread_id_not_null NOT NULL,
    projection_epoch text CONSTRAINT thread_entity_projection_epoch_not_null NOT NULL,
    entity_kind text CONSTRAINT thread_entity_entity_kind_not_null NOT NULL,
    entity_id text CONSTRAINT thread_entity_entity_id_not_null NOT NULL,
    cursor bigint CONSTRAINT thread_entity_cursor_not_null NOT NULL,
    revision_cursor bigint CONSTRAINT thread_entity_revision_cursor_not_null NOT NULL,
    pending boolean CONSTRAINT thread_entity_pending_not_null NOT NULL,
    entity_index bigint CONSTRAINT thread_entity_entity_index_not_null NOT NULL,
    state bytea CONSTRAINT thread_entity_state_pb_not_null NOT NULL
);

CREATE TABLE public.session_view_evidence (
    session_id uuid CONSTRAINT thread_evidence_thread_id_not_null NOT NULL,
    projection_epoch text CONSTRAINT thread_evidence_projection_epoch_not_null NOT NULL,
    entity_cursor bigint CONSTRAINT thread_evidence_entity_cursor_not_null NOT NULL,
    observation_cursor bigint CONSTRAINT thread_evidence_observation_cursor_not_null NOT NULL
);

CREATE TABLE public.session_view_native_link (
    session_id uuid CONSTRAINT thread_native_link_thread_id_not_null NOT NULL,
    projection_epoch text CONSTRAINT thread_native_link_projection_epoch_not_null NOT NULL,
    entity_cursor bigint CONSTRAINT thread_native_link_entity_cursor_not_null NOT NULL,
    observation_cursor bigint CONSTRAINT thread_native_link_observation_cursor_not_null NOT NULL,
    source_sequence bigint CONSTRAINT thread_native_link_source_sequence_not_null NOT NULL
);

CREATE TABLE public.session_view_payload_chunk (
    session_id uuid CONSTRAINT thread_payload_chunk_thread_id_not_null NOT NULL,
    projection_epoch text CONSTRAINT thread_payload_chunk_projection_epoch_not_null NOT NULL,
    owner_cursor bigint CONSTRAINT thread_payload_chunk_owner_cursor_not_null NOT NULL,
    owner_id text CONSTRAINT thread_payload_chunk_owner_id_not_null NOT NULL,
    field text CONSTRAINT thread_payload_chunk_field_not_null NOT NULL,
    generation bigint CONSTRAINT thread_payload_chunk_generation_not_null NOT NULL,
    chunk_index bigint CONSTRAINT thread_payload_chunk_chunk_index_not_null NOT NULL,
    text json CONSTRAINT thread_payload_chunk_text_not_null NOT NULL
);

CREATE TABLE public.session_view_payload_manifest (
    session_id uuid CONSTRAINT thread_payload_manifest_thread_id_not_null NOT NULL,
    projection_epoch text CONSTRAINT thread_payload_manifest_projection_epoch_not_null NOT NULL,
    owner_cursor bigint CONSTRAINT thread_payload_manifest_owner_cursor_not_null NOT NULL,
    owner_id text CONSTRAINT thread_payload_manifest_owner_id_not_null NOT NULL,
    field text CONSTRAINT thread_payload_manifest_field_not_null NOT NULL,
    generation bigint CONSTRAINT thread_payload_manifest_generation_not_null NOT NULL,
    revision_cursor bigint CONSTRAINT thread_payload_manifest_revision_cursor_not_null NOT NULL,
    chunk_count bigint CONSTRAINT thread_payload_manifest_chunk_count_not_null NOT NULL,
    content_bytes bigint CONSTRAINT thread_payload_manifest_content_bytes_not_null NOT NULL
);

INSERT INTO public.history_store (singleton, store_id) VALUES (true, 'fba46236-7fbc-4432-a168-1fcb6d954929');

ALTER TABLE ONLY public.history_service_background_migration
    ADD CONSTRAINT history_service_background_migration_pkey PRIMARY KEY (name);

ALTER TABLE ONLY public.history_store
    ADD CONSTRAINT history_store_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.session_event_removed_range
    ADD CONSTRAINT removed_range_position UNIQUE (session_id, "position");

ALTER TABLE public.session_event_block
    ADD CONSTRAINT session_event_block_metadata_present CHECK (((block_format IS NOT NULL) AND ((block_format = 'unknown'::text) OR (uncompressed_bytes IS NOT NULL)))) NOT VALID;

ALTER TABLE ONLY public.session_event_block
    ADD CONSTRAINT session_event_block_pkey PRIMARY KEY (session_id, first_cursor);

ALTER TABLE ONLY public.session_event
    ADD CONSTRAINT session_event_pkey PRIMARY KEY (session_id, cursor);

ALTER TABLE ONLY public.session_event_removed_range
    ADD CONSTRAINT session_event_removed_range_pkey PRIMARY KEY (session_id, first_cursor);

ALTER TABLE ONLY public.session_event_settled_range
    ADD CONSTRAINT session_event_settled_range_pkey PRIMARY KEY (session_id, first_cursor);

ALTER TABLE ONLY public.session_event_settlement
    ADD CONSTRAINT session_event_settlement_pkey PRIMARY KEY (session_id, completion_cursor);

ALTER TABLE ONLY public.session_fold_pending
    ADD CONSTRAINT session_fold_pending_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_history
    ADD CONSTRAINT session_history_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.session_projection_lease
    ADD CONSTRAINT session_projection_lease_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_view_checkpoint
    ADD CONSTRAINT thread_checkpoint_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_view_entity
    ADD CONSTRAINT thread_entity_pkey PRIMARY KEY (session_id, projection_epoch, entity_kind, entity_id);

ALTER TABLE ONLY public.session_view_evidence
    ADD CONSTRAINT thread_evidence_pkey PRIMARY KEY (session_id, projection_epoch, entity_cursor, observation_cursor);

ALTER TABLE ONLY public.session_history_summary
    ADD CONSTRAINT thread_history_summary_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_view_native_link
    ADD CONSTRAINT thread_native_link_pkey PRIMARY KEY (session_id, projection_epoch, entity_cursor, observation_cursor, source_sequence);

ALTER TABLE ONLY public.session_view_payload_chunk
    ADD CONSTRAINT thread_payload_chunk_pkey PRIMARY KEY (session_id, projection_epoch, owner_cursor, owner_id, field, generation, chunk_index);

ALTER TABLE ONLY public.session_view_payload_manifest
    ADD CONSTRAINT thread_payload_manifest_pkey PRIMARY KEY (session_id, projection_epoch, owner_cursor, owner_id, field, generation, revision_cursor);

CREATE INDEX ix_history_execution_identity_recorded ON public.session_history USING btree (execution_identity_name, execution_identity_uid, recorded_position) WHERE (execution_identity_uid IS NOT NULL);

CREATE INDEX ix_history_execution_principal_recorded ON public.session_history USING btree (execution_principal_namespace, execution_principal_name, execution_principal_uid, recorded_position);

CREATE INDEX ix_session_event_block_kind_first ON public.session_event_block USING btree (session_id, kind, first_cursor);

CREATE INDEX ix_session_event_block_kind_last ON public.session_event_block USING btree (session_id, kind, last_cursor);

CREATE INDEX ix_session_event_compactable_cursor ON public.session_event USING btree (session_id, kind, cursor) WHERE compactable;

CREATE INDEX ix_session_event_kind_cursor ON public.session_event USING btree (session_id, kind, cursor);

CREATE INDEX ix_thread_entity_scope_cursor ON public.session_view_entity USING btree (session_id, projection_epoch, cursor, entity_kind, entity_id);

CREATE UNIQUE INDEX ix_thread_entity_scope_entity_index ON public.session_view_entity USING btree (session_id, projection_epoch, entity_index);

CREATE INDEX ix_thread_entity_scope_pending_cursor ON public.session_view_entity USING btree (session_id, projection_epoch, cursor, entity_kind, entity_id) WHERE pending;

CREATE INDEX ix_thread_entity_scope_revision ON public.session_view_entity USING btree (session_id, projection_epoch, revision_cursor);

CREATE INDEX ix_thread_entity_scope_segment_cursor ON public.session_view_entity USING btree (session_id, projection_epoch, cursor) WHERE (entity_kind = ANY (ARRAY['item'::text, 'confirmed_input'::text, 'lifecycle'::text]));

CREATE INDEX ix_thread_history_summary_first_event ON public.session_history_summary USING btree (first_event_at, session_id);

CREATE UNIQUE INDEX ux_history_recorded_position ON public.session_history USING btree (recorded_position);

CREATE TRIGGER guard_removed_prefix BEFORE INSERT OR UPDATE ON public.session_event_removed_range FOR EACH ROW EXECUTE FUNCTION public.guard_protected_history_range();

CREATE TRIGGER guard_settled_prefix BEFORE INSERT OR UPDATE ON public.session_event_settled_range FOR EACH ROW EXECUTE FUNCTION public.guard_protected_history_range();

CREATE TRIGGER session_event_removed_range_position BEFORE INSERT ON public.session_event_removed_range FOR EACH ROW EXECUTE FUNCTION public.assign_removed_range_position();

CREATE TRIGGER session_history_fold_pending_insert AFTER INSERT ON public.session_history FOR EACH ROW EXECUTE FUNCTION public.mark_session_fold_pending();

CREATE TRIGGER session_history_fold_pending_update AFTER UPDATE OF last_cursor, feed_state ON public.session_history FOR EACH ROW WHEN (((old.last_cursor IS DISTINCT FROM new.last_cursor) OR (old.feed_state IS DISTINCT FROM new.feed_state))) EXECUTE FUNCTION public.mark_session_fold_pending();

CREATE TRIGGER set_block_metadata BEFORE INSERT OR UPDATE OF payload, block_format, uncompressed_bytes ON public.session_event_block FOR EACH ROW EXECUTE FUNCTION public.session_event_block_set_metadata();

ALTER TABLE ONLY public.session_event_block
    ADD CONSTRAINT session_event_block_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_history(id);

ALTER TABLE ONLY public.session_event_removed_range
    ADD CONSTRAINT session_event_removed_range_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_history(id);

ALTER TABLE ONLY public.session_event
    ADD CONSTRAINT session_event_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_history(id);

ALTER TABLE ONLY public.session_event_settlement
    ADD CONSTRAINT session_event_settlement_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_history(id);

ALTER TABLE ONLY public.session_fold_pending
    ADD CONSTRAINT session_fold_pending_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_history(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.session_event_settled_range
    ADD CONSTRAINT settled_range_settlement FOREIGN KEY (session_id, completion_cursor) REFERENCES public.session_event_settlement(session_id, completion_cursor);
