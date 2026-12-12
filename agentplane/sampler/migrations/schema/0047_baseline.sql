-- +goose Up
-- Keep version 47 so Goose skips this bootstrap on databases already at that version.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT FROM central_sampler_goose_version WHERE version_id > 0)
        OR EXISTS (SELECT FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('central_sampler_goose_version', 'central_sampler_goose_version_id_seq')) THEN
        RAISE EXCEPTION 'Expected an empty database for sampler baseline 47. Check the database URL and Goose history before proceeding.';
    END IF;

    CREATE TABLE sampler_cell (
        id character varying NOT NULL,
        conversation_id uuid NOT NULL,
        generation integer NOT NULL,
        status character varying NOT NULL,
        CONSTRAINT sampler_cell_status_check CHECK (status IN ('live', 'completed', 'terminated', 'abandoned'))
    );

    CREATE TABLE sampler_command (
        session_id character varying NOT NULL,
        id character varying NOT NULL,
        payload bytea NOT NULL,
        admission integer NOT NULL,
        outcome integer NOT NULL,
        failure_reason character varying,
        admission_origin_source_id text,
        admission_event_at_seconds bigint,
        admission_event_at_nanos integer,
        CONSTRAINT sampler_command_admission_metadata_check CHECK ((((admission_origin_source_id IS NULL) AND (admission_event_at_seconds IS NULL) AND (admission_event_at_nanos IS NULL)) OR ((admission_origin_source_id IS NOT NULL) AND (admission_event_at_seconds IS NOT NULL) AND (admission_event_at_nanos IS NOT NULL) AND (admission_event_at_nanos >= 0) AND (admission_event_at_nanos < 1000000000))))
    );

    CREATE TABLE sampler_content (
        id text NOT NULL,
        kind text NOT NULL,
        payload bytea NOT NULL
    );

    CREATE TABLE sampler_context (
        id text NOT NULL,
        api text NOT NULL,
        parent_id text,
        content_id text NOT NULL,
        item_count bigint NOT NULL,
        CONSTRAINT sampler_context_api_check CHECK ((api = ANY (ARRAY['responses'::text, 'anthropic_messages'::text, 'chat_completions'::text]))),
        CONSTRAINT sampler_context_item_count_check CHECK ((item_count > 0))
    );

    CREATE TABLE sampler_conversation (
        id uuid NOT NULL,
        generation integer DEFAULT 0 NOT NULL,
        owner uuid,
        lease_until timestamp with time zone,
        stopped boolean DEFAULT false NOT NULL,
        executor_session character varying,
        instructions text,
        context_tokens integer,
        executor_shell character varying,
        code_session_epoch integer DEFAULT 0 NOT NULL,
        code_host_instance uuid,
        api text NOT NULL,
        transcript_context_id text,
        active_context_id text,
        environment_context json,
        pending_intent_id uuid,
        pending_intent_kind text,
        transcript_control json,
        active_control json,
        CONSTRAINT sampler_conversation_api_check CHECK ((api = ANY (ARRAY['responses'::text, 'anthropic_messages'::text, 'chat_completions'::text]))),
        CONSTRAINT sampler_conversation_pending_intent_check CHECK ((((pending_intent_id IS NULL) AND (pending_intent_kind IS NULL)) OR ((pending_intent_id IS NOT NULL) AND (pending_intent_kind IS NOT NULL) AND (pending_intent_kind = ANY (ARRAY['cell'::text, 'sampling'::text, 'compaction'::text, 'interrupt'::text])))))
    );

    CREATE TABLE sampler_event (
        session_id character varying NOT NULL,
        sequence integer NOT NULL,
        entry bytea NOT NULL
    );

    CREATE TABLE sampler_event_block (
        session_id character varying NOT NULL,
        first_sequence integer NOT NULL,
        last_sequence integer NOT NULL,
        payload bytea NOT NULL,
        block_format text,
        uncompressed_bytes bigint,
        CONSTRAINT sampler_event_block_first_sequence_check CHECK ((first_sequence > 0)),
        CONSTRAINT sampler_event_block_range_check CHECK (((last_sequence >= first_sequence) AND ((last_sequence - first_sequence) < 256)))
    );

    CREATE TABLE sampler_export_checkpoint (
        session_id character varying NOT NULL,
        destination character varying NOT NULL,
        cursor integer NOT NULL
    );

    CREATE TABLE sampler_intent (
        id uuid NOT NULL,
        conversation_id uuid NOT NULL,
        generation integer NOT NULL,
        provider_step_id uuid,
        provider_attempt_no smallint,
        provider_attempt_budget smallint,
        provider_attempt_lease_until timestamp with time zone,
        provider_retry_not_before timestamp with time zone,
        previous_provider_intent_id uuid,
        provider_command_id character varying,
        dispatch_turn_id character varying,
        dispatch_sequence integer,
        request_json json,
        result_json json,
        effect_kind text,
        provider_result_status text,
        provider_has_result_status boolean,
        provider_failure_class text,
        provider_retry_suppression text,
        provider_has_retry_suppression boolean,
        provider_capacity_retry_until timestamp with time zone,
        CONSTRAINT sampler_intent_dispatch_projection_check CHECK ((((dispatch_turn_id IS NULL) AND (dispatch_sequence IS NULL)) OR ((dispatch_turn_id IS NOT NULL) AND (dispatch_sequence IS NOT NULL) AND (dispatch_sequence > 0)))),
        CONSTRAINT sampler_intent_effect_input_check CHECK (((effect_kind IS NOT NULL) AND (request_json IS NOT NULL))),
        CONSTRAINT sampler_intent_provider_attempt_fields_check CHECK ((((effect_kind = ANY (ARRAY['sampling'::text, 'compaction'::text])) AND (provider_step_id IS NOT NULL) AND (provider_attempt_no IS NOT NULL) AND (provider_attempt_no > 0) AND (provider_attempt_budget IS NOT NULL) AND (provider_attempt_budget >= provider_attempt_no) AND (provider_attempt_lease_until IS NOT NULL) AND (((provider_attempt_no = 1) AND (provider_step_id = id) AND (previous_provider_intent_id IS NULL)) OR ((provider_attempt_no > 1) AND (previous_provider_intent_id IS NOT NULL)))) OR ((effect_kind <> ALL (ARRAY['sampling'::text, 'compaction'::text])) AND (provider_step_id IS NULL) AND (provider_attempt_no IS NULL) AND (provider_attempt_budget IS NULL) AND (provider_attempt_lease_until IS NULL) AND (provider_retry_not_before IS NULL) AND (previous_provider_intent_id IS NULL) AND (provider_command_id IS NULL))))
    );

    CREATE TABLE sampler_intent_source (
        intent_id uuid NOT NULL,
        source_sequence integer NOT NULL,
        CONSTRAINT sampler_intent_source_source_sequence_check CHECK ((source_sequence > 0))
    );

    CREATE TABLE sampler_intent_started_item (
        intent_id uuid NOT NULL,
        item_id character varying NOT NULL
    );

    CREATE TABLE sampler_interrupt (
        id uuid NOT NULL,
        conversation_id uuid NOT NULL,
        generation integer NOT NULL,
        target_turn character varying,
        result_json json
    );

    CREATE TABLE sampler_model_request (
        id uuid NOT NULL,
        conversation_id uuid NOT NULL,
        "position" bigint NOT NULL,
        context_id text,
        profile_id text NOT NULL,
        source_context_id text,
        projection_key text DEFAULT ''::text NOT NULL,
        prefix_ids text[] DEFAULT '{}'::text[] NOT NULL,
        suffix_ids text[] DEFAULT '{}'::text[] NOT NULL
    );

    ALTER TABLE sampler_model_request ALTER COLUMN "position" ADD GENERATED BY DEFAULT AS IDENTITY (
        SEQUENCE NAME sampler_model_request_position_seq
        START WITH 1
        INCREMENT BY 1
        NO MINVALUE
        NO MAXVALUE
        CACHE 1
    );

    CREATE TABLE sampler_notification (
        conversation_id uuid NOT NULL,
        sequence bigint NOT NULL,
        call_id character varying NOT NULL,
        cell_id character varying NOT NULL,
        text text NOT NULL
    );

    ALTER TABLE sampler_notification ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
        SEQUENCE NAME sampler_notification_sequence_seq
        START WITH 1
        INCREMENT BY 1
        NO MINVALUE
        NO MAXVALUE
        CACHE 1
    );

    CREATE TABLE sampler_process (
        id character varying NOT NULL,
        conversation_id uuid NOT NULL,
        generation integer NOT NULL,
        after_seq integer,
        status character varying NOT NULL,
        tty boolean NOT NULL,
        exit_code integer,
        buffered_output bytea DEFAULT '\x'::bytea NOT NULL,
        model_session_id integer,
        omitted_bytes bigint DEFAULT 0 NOT NULL,
        CONSTRAINT sampler_process_status_check CHECK (status IN ('starting', 'running', 'exited', 'exited_unread', 'abandoned', 'unknown'))
    );

    CREATE TABLE sampler_session (
        id character varying NOT NULL,
        conversation_id uuid NOT NULL,
        account_uid character varying NOT NULL,
        configuration bytea NOT NULL,
        model character varying NOT NULL,
        effort character varying NOT NULL,
        source_id character varying NOT NULL,
        cursor integer DEFAULT 0 NOT NULL,
        active_turn character varying,
        active_command character varying,
        workspace_prepared boolean DEFAULT false NOT NULL,
        setup_state integer DEFAULT 1 NOT NULL,
        setup_started boolean DEFAULT false NOT NULL,
        blocked boolean DEFAULT false NOT NULL,
        blocked_reason character varying,
        service_spiffe_id text,
        CONSTRAINT sampler_session_owner_kind CHECK ((((service_spiffe_id IS NULL) AND ((account_uid)::text <> ''::text)) OR ((service_spiffe_id IS NOT NULL) AND (service_spiffe_id ~~ 'spiffe://agentplane/%'::text) AND ((account_uid)::text = ''::text))))
    );

    ALTER TABLE sampler_cell
        ADD CONSTRAINT sampler_cell_pkey PRIMARY KEY (id, conversation_id, generation);

    ALTER TABLE sampler_command
        ADD CONSTRAINT sampler_command_pkey PRIMARY KEY (session_id, id);

    ALTER TABLE sampler_content
        ADD CONSTRAINT sampler_content_pkey PRIMARY KEY (id);

    ALTER TABLE sampler_context
        ADD CONSTRAINT sampler_context_pkey PRIMARY KEY (id);

    ALTER TABLE sampler_conversation
        ADD CONSTRAINT sampler_conversation_pkey PRIMARY KEY (id);

    ALTER TABLE sampler_event_block
        ADD CONSTRAINT sampler_event_block_pkey PRIMARY KEY (session_id, first_sequence);

    ALTER TABLE sampler_event
        ADD CONSTRAINT sampler_event_pkey PRIMARY KEY (session_id, sequence);

    ALTER TABLE sampler_export_checkpoint
        ADD CONSTRAINT sampler_export_checkpoint_pkey PRIMARY KEY (session_id, destination);

    ALTER TABLE sampler_intent
        ADD CONSTRAINT sampler_intent_pkey PRIMARY KEY (id);

    ALTER TABLE sampler_intent_source
        ADD CONSTRAINT sampler_intent_source_pkey PRIMARY KEY (intent_id, source_sequence);

    ALTER TABLE sampler_intent_started_item
        ADD CONSTRAINT sampler_intent_started_item_pkey PRIMARY KEY (intent_id, item_id);

    ALTER TABLE sampler_interrupt
        ADD CONSTRAINT sampler_interrupt_pkey PRIMARY KEY (id);

    ALTER TABLE sampler_model_request
        ADD CONSTRAINT sampler_model_request_pkey PRIMARY KEY (id);

    ALTER TABLE sampler_notification
        ADD CONSTRAINT sampler_notification_pkey PRIMARY KEY (conversation_id, sequence);

    ALTER TABLE sampler_process
        ADD CONSTRAINT sampler_process_pkey PRIMARY KEY (id);

    ALTER TABLE sampler_session
        ADD CONSTRAINT sampler_session_conversation_id_key UNIQUE (conversation_id);

    ALTER TABLE sampler_session
        ADD CONSTRAINT sampler_session_pkey PRIMARY KEY (id);

    CREATE INDEX sampler_cell_live_conversation_idx ON sampler_cell USING btree (conversation_id, id) INCLUDE (generation) WHERE ((status)::text = 'live'::text);

    CREATE INDEX sampler_command_queue_idx ON sampler_command USING btree (session_id, admission) WHERE (outcome = 1);

    CREATE UNIQUE INDEX sampler_intent_provider_attempt_step_idx ON sampler_intent USING btree (provider_step_id, provider_attempt_no) WHERE (provider_step_id IS NOT NULL);

    CREATE INDEX sampler_intent_provider_command_idx ON sampler_intent USING btree (conversation_id, provider_command_id, generation) WHERE (provider_command_id IS NOT NULL);

    CREATE UNIQUE INDEX sampler_intent_provider_predecessor_idx ON sampler_intent USING btree (previous_provider_intent_id) WHERE (previous_provider_intent_id IS NOT NULL);

    CREATE INDEX sampler_intent_provider_retry_due_idx ON sampler_intent USING btree (provider_retry_not_before, conversation_id, provider_step_id) WHERE (provider_retry_not_before IS NOT NULL);

    CREATE INDEX sampler_intent_raw_unresolved_idx ON sampler_intent USING btree (conversation_id) WHERE (result_json IS NULL);

    CREATE INDEX sampler_interrupt_raw_pending_idx ON sampler_interrupt USING btree (conversation_id, generation) WHERE (result_json IS NULL);

    CREATE INDEX sampler_model_request_latest_idx ON sampler_model_request USING btree (conversation_id, "position" DESC);

    CREATE INDEX sampler_process_blocking_cause_idx ON sampler_process USING btree (conversation_id, id) WHERE status NOT IN ('exited', 'exited_unread', 'abandoned');

    CREATE UNIQUE INDEX sampler_process_model_session_idx ON sampler_process USING btree (conversation_id, model_session_id) WHERE ((model_session_id IS NOT NULL) AND ((status)::text <> 'exited'::text));

    CREATE FUNCTION notify_sampler_turn() RETURNS trigger
        LANGUAGE plpgsql
        AS $$
    DECLARE
        conversation uuid;
    BEGIN
        IF TG_TABLE_NAME = 'sampler_interrupt' THEN
            conversation := NEW.conversation_id;
        ELSE
            SELECT conversation_id INTO STRICT conversation FROM sampler_session WHERE id = NEW.session_id;
        END IF;
        PERFORM pg_notify('central_sampler_turn', conversation::text);
        RETURN NULL;
    END;
    $$;

    CREATE FUNCTION sampler_effect_backfill_ready() RETURNS boolean
        LANGUAGE sql STABLE
        AS $$
        SELECT EXISTS (
            SELECT 1 FROM pg_constraint
            WHERE conrelid = 'sampler_intent'::regclass
              AND conname = 'sampler_intent_effect_input_check' AND convalidated
        );
    $$;

    CREATE FUNCTION sampler_event_block_set_metadata() RETURNS trigger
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
            NEW.block_format := 'unknown';
            NEW.uncompressed_bytes := NULL;
        END IF;
        RETURN NEW;
    END $$;

    CREATE TRIGGER sampler_command_wakeup AFTER INSERT ON sampler_command FOR EACH ROW EXECUTE FUNCTION notify_sampler_turn();

    CREATE TRIGGER sampler_interrupt_wakeup AFTER INSERT ON sampler_interrupt FOR EACH ROW EXECUTE FUNCTION notify_sampler_turn();

    CREATE TRIGGER set_block_metadata BEFORE INSERT OR UPDATE OF payload, block_format, uncompressed_bytes ON sampler_event_block FOR EACH ROW EXECUTE FUNCTION sampler_event_block_set_metadata();

    ALTER TABLE sampler_cell
        ADD CONSTRAINT sampler_cell_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id);

    ALTER TABLE sampler_command
        ADD CONSTRAINT sampler_command_session_id_fkey FOREIGN KEY (session_id) REFERENCES sampler_session(id);

    ALTER TABLE sampler_context
        ADD CONSTRAINT sampler_context_content_id_fkey FOREIGN KEY (content_id) REFERENCES sampler_content(id);

    ALTER TABLE sampler_context
        ADD CONSTRAINT sampler_context_parent_id_fkey FOREIGN KEY (parent_id) REFERENCES sampler_context(id);

    ALTER TABLE sampler_conversation
        ADD CONSTRAINT sampler_conversation_active_context_id_fkey FOREIGN KEY (active_context_id) REFERENCES sampler_context(id);

    ALTER TABLE sampler_conversation
        ADD CONSTRAINT sampler_conversation_transcript_context_id_fkey FOREIGN KEY (transcript_context_id) REFERENCES sampler_context(id);

    ALTER TABLE sampler_event_block
        ADD CONSTRAINT sampler_event_block_session_id_fkey FOREIGN KEY (session_id) REFERENCES sampler_session(id);

    ALTER TABLE sampler_event
        ADD CONSTRAINT sampler_event_session_id_fkey FOREIGN KEY (session_id) REFERENCES sampler_session(id);

    ALTER TABLE sampler_export_checkpoint
        ADD CONSTRAINT sampler_export_checkpoint_session_id_fkey FOREIGN KEY (session_id) REFERENCES sampler_session(id);

    ALTER TABLE sampler_intent
        ADD CONSTRAINT sampler_intent_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id);

    ALTER TABLE sampler_intent
        ADD CONSTRAINT sampler_intent_provider_previous_fk FOREIGN KEY (previous_provider_intent_id) REFERENCES sampler_intent(id);

    ALTER TABLE sampler_intent
        ADD CONSTRAINT sampler_intent_provider_step_fk FOREIGN KEY (provider_step_id) REFERENCES sampler_intent(id) DEFERRABLE INITIALLY DEFERRED;

    ALTER TABLE sampler_intent_source
        ADD CONSTRAINT sampler_intent_source_intent_id_fkey FOREIGN KEY (intent_id) REFERENCES sampler_intent(id) ON DELETE CASCADE;

    ALTER TABLE sampler_intent_started_item
        ADD CONSTRAINT sampler_intent_started_item_intent_id_fkey FOREIGN KEY (intent_id) REFERENCES sampler_intent(id) ON DELETE CASCADE;

    ALTER TABLE sampler_interrupt
        ADD CONSTRAINT sampler_interrupt_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id);

    ALTER TABLE sampler_model_request
        ADD CONSTRAINT sampler_model_request_context_id_fkey FOREIGN KEY (context_id) REFERENCES sampler_context(id);

    ALTER TABLE sampler_model_request
        ADD CONSTRAINT sampler_model_request_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id);

    ALTER TABLE sampler_model_request
        ADD CONSTRAINT sampler_model_request_id_fkey FOREIGN KEY (id) REFERENCES sampler_intent(id);

    ALTER TABLE sampler_model_request
        ADD CONSTRAINT sampler_model_request_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES sampler_content(id);

    ALTER TABLE sampler_model_request
        ADD CONSTRAINT sampler_model_request_source_context_id_fkey FOREIGN KEY (source_context_id) REFERENCES sampler_context(id);

    ALTER TABLE sampler_notification
        ADD CONSTRAINT sampler_notification_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id);

    ALTER TABLE sampler_process
        ADD CONSTRAINT sampler_process_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id);

    ALTER TABLE sampler_session
        ADD CONSTRAINT sampler_session_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id);
END
$baseline$;
-- +goose StatementEnd
