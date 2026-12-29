-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM central_sampler_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('central_sampler_goose_version', 'central_sampler_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'central_sampler v85 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

-- +goose StatementBegin
CREATE FUNCTION public.enqueue_executor_selection() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF EXISTS (SELECT FROM added) THEN
        UPDATE central_sampler_background_migration SET cursor=NULL, pass_skipped=0,
            pass=pass+1, finished_at=NULL WHERE name='session_executor_uids';
        IF NOT FOUND THEN
            RAISE EXCEPTION 'executor selection requires sampler migration 80';
        END IF;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.notify_sampler_activity() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    prior_id text;
    current_id text;
    conversation uuid;
BEGIN
    CASE TG_TABLE_NAME
        WHEN 'sampler_session' THEN
            prior_id := OLD.id;
            current_id := NEW.id;
        WHEN 'sampler_command' THEN
            prior_id := OLD.session_id;
            current_id := NEW.session_id;
        ELSE
            IF TG_TABLE_NAME = 'sampler_conversation' THEN
                conversation := NEW.id;
            ELSE
                conversation := COALESCE(NEW.conversation_id, OLD.conversation_id);
            END IF;
            -- conversation_id is unique. Membership changes notify directly,
            -- including when the Session is already gone.
            SELECT id INTO current_id FROM sampler_session WHERE conversation_id = conversation;
    END CASE;
    IF prior_id IS NOT NULL AND prior_id IS DISTINCT FROM current_id THEN
        PERFORM pg_notify('central_sampler_activity', prior_id);
    END IF;
    IF current_id IS NOT NULL THEN
        PERFORM pg_notify('central_sampler_activity', current_id);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.notify_sampler_turn() RETURNS trigger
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
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_begin_provider_attempt(intent uuid, conversation uuid, generation integer, kind text, input json, step uuid, attempt smallint, budget smallint, lease_seconds double precision, predecessor uuid, command character varying, context text, profile text, source_context text, projection text, prefix text[], suffix text[], route_api text, route_connection text, route_model text, route_url text) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE
    recipe uuid;
BEGIN
    INSERT INTO sampler_intent (id, conversation_id, generation, effect_kind, request_json)
    VALUES (intent, conversation, generation, kind, CASE WHEN profile IS NULL THEN input END);
    IF attempt = 1 THEN
        INSERT INTO sampler_model_step (step_id, conversation_id, command_id, kind, budget)
        VALUES (step, conversation, command, kind, budget);
    ELSE
        UPDATE sampler_provider_attempt a SET budget_at_retry = s.budget
        FROM sampler_model_step s
        WHERE s.step_id = step AND a.step_id = step AND a.intent_id = predecessor
            AND a.attempt_no = attempt - 1 AND a.budget_at_retry IS NULL
            AND s.command_id IS NOT DISTINCT FROM command AND s.kind = sampler_begin_provider_attempt.kind
            AND s.budget = sampler_begin_provider_attempt.budget AND s.budget >= attempt;
        IF NOT FOUND THEN
            RAISE check_violation USING MESSAGE = 'invalid provider retry frontier or budget';
        END IF;
    END IF;
    INSERT INTO sampler_provider_attempt (intent_id, step_id, conversation_id, attempt_no, predecessor_id, lease_until)
    VALUES (intent, step, conversation, attempt, predecessor, clock_timestamp()+make_interval(secs=>lease_seconds));
    IF profile IS NULL THEN
        RETURN;
    END IF;

    recipe := sampler_matching_provider_recipe(predecessor, input, context, profile, source_context, projection, prefix, suffix);
    IF recipe IS NULL THEN
        recipe := intent;
        INSERT INTO sampler_request_recipe (
            step_id, recipe_id, request_json, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids,
            api, connection, provider_model, url
        ) VALUES (
            step, recipe, input, context, profile, source_context, projection, prefix, suffix,
            route_api, route_connection, route_model, route_url
        );
    END IF;
    UPDATE sampler_provider_attempt SET recipe_id = recipe, request_position = nextval('sampler_provider_request_position_seq')
    WHERE intent_id = intent;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_check_attempt_budget() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_TABLE_NAME = 'sampler_model_step' THEN
        IF EXISTS (SELECT FROM sampler_provider_attempt WHERE step_id = NEW.step_id AND attempt_no > NEW.budget) THEN
            RAISE check_violation USING MESSAGE = 'provider budget below an existing attempt';
        END IF;
    ELSIF NOT EXISTS (
        SELECT FROM sampler_model_step s JOIN sampler_intent i ON i.id = NEW.intent_id
        WHERE s.step_id = NEW.step_id AND s.kind = i.effect_kind AND i.conversation_id = NEW.conversation_id
            AND s.budget >= NEW.attempt_no
    ) THEN
        RAISE check_violation USING MESSAGE = 'invalid provider effect or attempt beyond its step budget';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_event_block_set_metadata() RETURNS trigger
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

-- +goose StatementBegin
CREATE FUNCTION public.sampler_index_transcript(cid uuid, style text, head text, prior text) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE
    node text := head;
    parent text;
    ordinal bigint;
    expected bigint;
BEGIN
    WHILE node IS DISTINCT FROM prior LOOP
        SELECT parent_id, item_count INTO STRICT parent, ordinal
        FROM sampler_context WHERE id=node AND api=style;
        IF expected IS NOT NULL AND ordinal <> expected THEN
            RAISE EXCEPTION 'Broken transcript chain in conversation %', cid;
        END IF;
        INSERT INTO sampler_transcript_record VALUES (cid, ordinal, node);
        expected := ordinal - 1;
        node := parent;
    END LOOP;
    IF prior IS NULL AND expected <> 0 OR prior IS NOT NULL AND NOT EXISTS (
        SELECT FROM sampler_transcript_record
        WHERE conversation_id=cid AND sequence=expected AND context_id=prior
    ) THEN
        RAISE EXCEPTION 'Transcript does not extend conversation %', cid;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_matching_provider_recipe(predecessor uuid, input json, context text, profile text, source_context text, projection text, prefix text[], suffix text[]) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
    SELECT r.recipe_id
    FROM sampler_provider_attempt a JOIN sampler_request_recipe r USING (step_id, recipe_id)
    WHERE a.intent_id = predecessor AND a.retry_suppression IS DISTINCT FROM 'host_loss'
      AND ROW(r.request_json::text, r.context_id, r.profile_id, r.source_context_id, r.projection_key,
          r.prefix_ids, r.suffix_ids) IS NOT DISTINCT FROM
          ROW(input::text, context, profile, source_context, projection, prefix, suffix)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_publish_transcript() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.transcript_context_id IS DISTINCT FROM OLD.transcript_context_id THEN
        PERFORM sampler_index_transcript(NEW.id, NEW.api, NEW.transcript_context_id, OLD.transcript_context_id);
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_require_provider_attempt() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    target uuid;
BEGIN
    IF TG_TABLE_NAME = 'sampler_intent' THEN
        target := NEW.id;
    ELSE
        target := OLD.intent_id;
    END IF;
    IF EXISTS (
        SELECT FROM sampler_intent i
        LEFT JOIN sampler_provider_attempt a ON a.intent_id = i.id
        LEFT JOIN sampler_model_step s USING (step_id)
        WHERE i.id = target AND (i.effect_kind IN ('sampling', 'compaction') OR a.intent_id IS NOT NULL)
            AND ROW(i.conversation_id, i.effect_kind) IS DISTINCT FROM ROW(a.conversation_id, s.kind)
    ) THEN
        RAISE check_violation USING MESSAGE = 'provider effect requires a matching provider attempt';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_require_provider_input() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    intent uuid;
BEGIN
    IF TG_TABLE_NAME = 'sampler_intent' THEN
        intent := NEW.id;
    ELSE
        intent := OLD.intent_id;
    END IF;
    IF EXISTS (
        SELECT 1 FROM sampler_intent i
        LEFT JOIN sampler_provider_attempt a ON a.intent_id = i.id
        WHERE i.id = intent AND i.request_json IS NULL AND a.recipe_id IS NULL
    ) THEN
        RAISE check_violation USING MESSAGE = 'a sampler intent without its own input requires a frozen recipe';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.sampler_stamp_native_recovery_wait() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.native_recovery_waiting_since := CASE WHEN NEW.awaiting_native_recovery_turn THEN statement_timestamp() END;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TABLE public.central_sampler_background_migration (
    name text NOT NULL,
    cursor json,
    pass integer DEFAULT 1 NOT NULL,
    rows_done bigint DEFAULT 0 NOT NULL,
    pass_skipped bigint DEFAULT 0 NOT NULL,
    finished_at timestamptz,
    last_error text,
    holder uuid,
    lease_until timestamp with time zone,
    generation bigint DEFAULT 0 NOT NULL,
    CONSTRAINT central_sampler_background_migration_pass_check CHECK ((pass > 0)),
    CONSTRAINT central_sampler_background_migration_pass_skipped_check CHECK ((pass_skipped >= 0)),
    CONSTRAINT central_sampler_background_migration_rows_done_check CHECK ((rows_done >= 0))
);

CREATE TABLE public.sampler_cell (
    id character varying NOT NULL,
    conversation_id uuid NOT NULL,
    generation integer NOT NULL,
    status character varying NOT NULL,
    CONSTRAINT sampler_cell_status_check CHECK (((status)::text = ANY (ARRAY[('live'::character varying)::text, ('completed'::character varying)::text, ('terminated'::character varying)::text, ('abandoned'::character varying)::text])))
);

CREATE TABLE public.sampler_command (
    session_id character varying NOT NULL,
    id character varying NOT NULL,
    payload bytea NOT NULL,
    admission integer NOT NULL,
    outcome integer NOT NULL,
    failure_reason character varying,
    admission_origin_source_id text NOT NULL,
    admission_event_at_seconds bigint NOT NULL,
    admission_event_at_nanos integer NOT NULL,
    CONSTRAINT sampler_command_admission_valid CHECK (((admission > 0) AND (admission_origin_source_id <> ''::text) AND ((admission_event_at_seconds >= '-62135596800'::bigint) AND (admission_event_at_seconds <= '253402300799'::bigint)) AND ((admission_event_at_nanos >= 0) AND (admission_event_at_nanos <= 999999999))))
);

CREATE TABLE public.sampler_compaction_adoption (
    conversation_id uuid NOT NULL,
    intent_id uuid NOT NULL,
    source_context_id text,
    replacement_context_id text NOT NULL,
    transcript_sequence bigint NOT NULL,
    transcript_context_id text,
    turn_complete boolean NOT NULL,
    CONSTRAINT sampler_compaction_adoption_check CHECK (((transcript_sequence = 0) = (transcript_context_id IS NULL))),
    CONSTRAINT sampler_compaction_adoption_transcript_sequence_check CHECK ((transcript_sequence >= 0))
);

CREATE TABLE public.sampler_content (
    id text NOT NULL,
    kind text NOT NULL,
    payload bytea NOT NULL
);

CREATE TABLE public.sampler_context (
    id text NOT NULL,
    api text NOT NULL,
    parent_id text,
    content_id text NOT NULL,
    item_count bigint NOT NULL,
    CONSTRAINT sampler_context_api_check CHECK ((api = ANY (ARRAY['responses'::text, 'anthropic_messages'::text, 'chat_completions'::text]))),
    CONSTRAINT sampler_context_item_count_check CHECK ((item_count > 0))
);

CREATE TABLE public.sampler_conversation (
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
    current_adoption_id uuid,
    CONSTRAINT sampler_conversation_api_check CHECK ((api = ANY (ARRAY['responses'::text, 'anthropic_messages'::text, 'chat_completions'::text]))),
    CONSTRAINT sampler_conversation_pending_intent_check CHECK ((((pending_intent_id IS NULL) AND (pending_intent_kind IS NULL)) OR ((pending_intent_id IS NOT NULL) AND (pending_intent_kind IS NOT NULL) AND (pending_intent_kind = ANY (ARRAY['cell'::text, 'sampling'::text, 'compaction'::text, 'interrupt'::text])))))
);

CREATE TABLE public.sampler_event (
    session_id character varying NOT NULL,
    sequence integer NOT NULL,
    entry bytea NOT NULL
);

CREATE TABLE public.sampler_event_block (
    session_id character varying NOT NULL,
    first_sequence integer NOT NULL,
    last_sequence integer NOT NULL,
    payload bytea NOT NULL,
    block_format text,
    uncompressed_bytes bigint,
    CONSTRAINT sampler_event_block_first_sequence_check CHECK ((first_sequence > 0)),
    CONSTRAINT sampler_event_block_range_check CHECK (((last_sequence >= first_sequence) AND ((last_sequence - first_sequence) < 256)))
);

CREATE TABLE public.sampler_executor_selection (
    session_id character varying NOT NULL,
    source_id character varying NOT NULL,
    identity_name character varying NOT NULL,
    identity_uid character varying NOT NULL,
    environment_uid uuid NOT NULL,
    environment_name character varying NOT NULL,
    environment_namespace character varying NOT NULL,
    CONSTRAINT sampler_executor_selection_environment_name_check CHECK (((environment_name)::text <> ''::text)),
    CONSTRAINT sampler_executor_selection_identity_name_check CHECK (((identity_name)::text <> ''::text)),
    CONSTRAINT sampler_executor_selection_identity_uid_check CHECK (((identity_uid)::text <> ''::text)),
    CONSTRAINT sampler_executor_selection_source_id_check CHECK (((source_id)::text <> ''::text))
);

CREATE TABLE public.sampler_export_checkpoint (
    session_id character varying NOT NULL,
    destination character varying NOT NULL,
    cursor integer NOT NULL
);

CREATE TABLE public.sampler_intent (
    id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    generation integer NOT NULL,
    dispatch_turn_id character varying,
    dispatch_sequence integer,
    request_json json,
    result_json json,
    effect_kind text,
    CONSTRAINT sampler_intent_dispatch_projection_check CHECK ((((dispatch_turn_id IS NULL) AND (dispatch_sequence IS NULL)) OR ((dispatch_turn_id IS NOT NULL) AND (dispatch_sequence IS NOT NULL) AND (dispatch_sequence > 0)))),
    CONSTRAINT sampler_intent_effect_input_check CHECK (((effect_kind IS NOT NULL) AND ((request_json IS NOT NULL) OR (effect_kind = ANY (ARRAY['sampling'::text, 'compaction'::text]))))),
    CONSTRAINT sampler_intent_effect_kind_check CHECK ((effect_kind = ANY (ARRAY['cell'::text, 'sampling'::text, 'compaction'::text, 'interrupt'::text, 'tool'::text, 'executor'::text, 'interrupt_process'::text])))
);

CREATE TABLE public.sampler_intent_source (
    intent_id uuid NOT NULL,
    source_sequence integer NOT NULL,
    CONSTRAINT sampler_intent_source_source_sequence_check CHECK ((source_sequence > 0))
);

CREATE TABLE public.sampler_intent_started_item (
    intent_id uuid NOT NULL,
    item_id character varying NOT NULL
);

CREATE TABLE public.sampler_interrupt (
    id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    generation integer NOT NULL,
    target_turn character varying,
    result_json json
);

CREATE TABLE public.sampler_journal_protection (
    session_id character varying NOT NULL,
    destination character varying NOT NULL,
    store_id uuid NOT NULL,
    verified_through integer NOT NULL,
    reclaimed_through integer DEFAULT 0 NOT NULL,
    writer_service_uri text NOT NULL,
    binding bytea NOT NULL,
    CONSTRAINT sampler_journal_protection_binding_check CHECK ((octet_length(binding) > 0)),
    CONSTRAINT sampler_journal_protection_check CHECK (((0 <= reclaimed_through) AND (reclaimed_through <= verified_through))),
    CONSTRAINT sampler_journal_protection_destination_check CHECK (((destination)::text <> ''::text)),
    CONSTRAINT sampler_journal_protection_store_id_check CHECK ((store_id <> '00000000-0000-0000-0000-000000000000'::uuid)),
    CONSTRAINT sampler_journal_protection_writer_service_uri_check CHECK ((writer_service_uri <> ''::text))
);

CREATE TABLE public.sampler_model_step (
    step_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    command_id character varying,
    kind text NOT NULL,
    budget smallint NOT NULL,
    CONSTRAINT sampler_model_step_budget_check CHECK ((budget > 0)),
    CONSTRAINT sampler_model_step_kind_check CHECK ((kind = ANY (ARRAY['sampling'::text, 'compaction'::text])))
);

CREATE TABLE public.sampler_native_recovery_totals (
    singleton boolean DEFAULT true NOT NULL,
    recoveries bigint DEFAULT 0 NOT NULL,
    abandoned_intents bigint DEFAULT 0 NOT NULL,
    abandoned_cells bigint DEFAULT 0 NOT NULL,
    abandoned_processes bigint DEFAULT 0 NOT NULL,
    successful_turns bigint DEFAULT 0 NOT NULL,
    repeated_recoveries bigint DEFAULT 0 NOT NULL,
    CONSTRAINT sampler_native_recovery_totals_singleton_check CHECK (singleton)
);

CREATE TABLE public.sampler_nested_execution (
    intent_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    generation integer NOT NULL,
    cell_id character varying NOT NULL,
    CONSTRAINT sampler_nested_execution_cell_id_check CHECK (((cell_id)::text <> ''::text))
);

CREATE TABLE public.sampler_notification (
    conversation_id uuid NOT NULL,
    sequence bigint NOT NULL,
    call_id character varying NOT NULL,
    cell_id character varying NOT NULL,
    text text NOT NULL
);

ALTER TABLE public.sampler_notification ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.sampler_notification_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.sampler_process (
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
    CONSTRAINT sampler_process_status_check CHECK (((status)::text = ANY (ARRAY[('starting'::character varying)::text, ('running'::character varying)::text, ('exited'::character varying)::text, ('exited_unread'::character varying)::text, ('abandoned'::character varying)::text, ('unknown'::character varying)::text])))
);

CREATE TABLE public.sampler_provider_attempt (
    intent_id uuid NOT NULL,
    step_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    attempt_no smallint NOT NULL,
    predecessor_id uuid,
    recipe_id uuid,
    request_position bigint,
    lease_until timestamp with time zone NOT NULL,
    retry_not_before timestamp with time zone,
    result_status text,
    has_result_status boolean,
    failure_class text,
    retry_suppression text,
    has_retry_suppression boolean,
    capacity_retry_until timestamp with time zone,
    budget_at_retry smallint,
    CONSTRAINT sampler_provider_attempt_attempt_no_check CHECK ((attempt_no > 0)),
    CONSTRAINT sampler_provider_attempt_check CHECK (((recipe_id IS NULL) = (request_position IS NULL))),
    CONSTRAINT sampler_provider_attempt_check1 CHECK ((((attempt_no = 1) AND (intent_id = step_id) AND (predecessor_id IS NULL)) OR ((attempt_no > 1) AND (predecessor_id IS NOT NULL))))
);

CREATE SEQUENCE public.sampler_provider_request_position_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE public.sampler_request_recipe (
    step_id uuid NOT NULL,
    recipe_id uuid NOT NULL,
    request_json json NOT NULL,
    context_id text,
    profile_id text NOT NULL,
    source_context_id text,
    projection_key text NOT NULL,
    prefix_ids text[] NOT NULL,
    suffix_ids text[] NOT NULL,
    api text NOT NULL,
    connection text NOT NULL,
    provider_model text NOT NULL,
    url text NOT NULL
);

CREATE TABLE public.sampler_session (
    id character varying NOT NULL,
    conversation_id uuid NOT NULL,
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
    service_spiffe_id text NOT NULL,
    awaiting_native_recovery_turn boolean DEFAULT false NOT NULL,
    native_recovery_waiting_since timestamp with time zone,
    CONSTRAINT sampler_session_service_owner CHECK ((service_spiffe_id ~~ 'spiffe://agentplane/%'::text))
);

CREATE TABLE public.sampler_tool_call (
    conversation_id uuid NOT NULL,
    call_id bytea NOT NULL,
    encoding text NOT NULL,
    source_record bigint NOT NULL,
    CONSTRAINT sampler_tool_call_call_id_check CHECK (((octet_length(call_id) >= 1) AND (octet_length(call_id) <= 256))),
    CONSTRAINT sampler_tool_call_encoding_check CHECK ((encoding = ANY (ARRAY['freeform'::text, 'json'::text]))),
    CONSTRAINT sampler_tool_call_source_record_check CHECK ((source_record > 0))
);

CREATE TABLE public.sampler_tool_dispatch (
    conversation_id uuid NOT NULL,
    call_id bytea NOT NULL,
    intent_id uuid NOT NULL,
    generation integer NOT NULL,
    cell_id character varying,
    starts_cell boolean DEFAULT false NOT NULL,
    CONSTRAINT sampler_tool_dispatch_check CHECK (((NOT starts_cell) OR (cell_id IS NOT NULL)))
);

CREATE VIEW public.sampler_tool_execution AS
 SELECT sampler_tool_dispatch.conversation_id,
    sampler_tool_dispatch.call_id,
    sampler_tool_dispatch.intent_id,
    sampler_tool_dispatch.generation,
    'cell'::text AS effect_kind,
    sampler_tool_dispatch.cell_id
   FROM public.sampler_tool_dispatch
UNION ALL
 SELECT n.conversation_id,
    d.call_id,
    n.intent_id,
    n.generation,
    i.effect_kind,
    n.cell_id
   FROM ((public.sampler_nested_execution n
     JOIN public.sampler_intent i ON ((i.id = n.intent_id)))
     LEFT JOIN public.sampler_tool_dispatch d ON ((d.starts_cell AND (d.conversation_id = n.conversation_id) AND (d.generation = n.generation) AND ((d.cell_id)::text = (n.cell_id)::text))));

CREATE TABLE public.sampler_tool_output (
    conversation_id uuid NOT NULL,
    call_id bytea NOT NULL,
    source_record bigint NOT NULL,
    output_kind text NOT NULL,
    CONSTRAINT sampler_tool_output_output_kind_check CHECK ((output_kind = ANY (ARRAY['result'::text, 'notification'::text]))),
    CONSTRAINT sampler_tool_output_source_record_check CHECK ((source_record > 0))
);

CREATE TABLE public.sampler_transcript_record (
    conversation_id uuid NOT NULL,
    sequence bigint NOT NULL,
    context_id text NOT NULL,
    CONSTRAINT sampler_transcript_record_sequence_check CHECK ((sequence > 0))
);

INSERT INTO public.central_sampler_background_migration (name, cursor, pass, rows_done, pass_skipped, finished_at, last_error, holder, lease_until, generation) VALUES ('session_executor_uids', NULL, 1, 0, 0, NULL, NULL, NULL, NULL, 0);
INSERT INTO public.central_sampler_background_migration (name, cursor, pass, rows_done, pass_skipped, finished_at, last_error, holder, lease_until, generation) VALUES ('session_executor_uids_historical', NULL, 1, 0, 0, NULL, NULL, NULL, NULL, 0);

INSERT INTO public.sampler_native_recovery_totals (singleton, recoveries, abandoned_intents, abandoned_cells, abandoned_processes, successful_turns, repeated_recoveries) VALUES (true, 0, 0, 0, 0, 0, 0);

ALTER TABLE ONLY public.central_sampler_background_migration
    ADD CONSTRAINT central_sampler_background_migration_pkey PRIMARY KEY (name);

ALTER TABLE ONLY public.sampler_cell
    ADD CONSTRAINT sampler_cell_pkey PRIMARY KEY (id, conversation_id, generation);

ALTER TABLE ONLY public.sampler_command
    ADD CONSTRAINT sampler_command_pkey PRIMARY KEY (session_id, id);

ALTER TABLE ONLY public.sampler_compaction_adoption
    ADD CONSTRAINT sampler_compaction_adoption_pkey PRIMARY KEY (conversation_id, intent_id);

ALTER TABLE ONLY public.sampler_content
    ADD CONSTRAINT sampler_content_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sampler_context
    ADD CONSTRAINT sampler_context_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sampler_conversation
    ADD CONSTRAINT sampler_conversation_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sampler_event_block
    ADD CONSTRAINT sampler_event_block_pkey PRIMARY KEY (session_id, first_sequence);

ALTER TABLE ONLY public.sampler_event
    ADD CONSTRAINT sampler_event_pkey PRIMARY KEY (session_id, sequence);

ALTER TABLE ONLY public.sampler_executor_selection
    ADD CONSTRAINT sampler_executor_selection_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.sampler_export_checkpoint
    ADD CONSTRAINT sampler_export_checkpoint_pkey PRIMARY KEY (session_id, destination);

ALTER TABLE ONLY public.sampler_intent
    ADD CONSTRAINT sampler_intent_id_conversation_generation_key UNIQUE (id, conversation_id, generation);

ALTER TABLE ONLY public.sampler_intent
    ADD CONSTRAINT sampler_intent_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sampler_intent_source
    ADD CONSTRAINT sampler_intent_source_pkey PRIMARY KEY (intent_id, source_sequence);

ALTER TABLE ONLY public.sampler_intent_started_item
    ADD CONSTRAINT sampler_intent_started_item_pkey PRIMARY KEY (intent_id, item_id);

ALTER TABLE ONLY public.sampler_interrupt
    ADD CONSTRAINT sampler_interrupt_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sampler_journal_protection
    ADD CONSTRAINT sampler_journal_protection_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.sampler_model_step
    ADD CONSTRAINT sampler_model_step_pkey PRIMARY KEY (step_id);

ALTER TABLE ONLY public.sampler_model_step
    ADD CONSTRAINT sampler_model_step_step_id_conversation_id_key UNIQUE (step_id, conversation_id);

ALTER TABLE ONLY public.sampler_native_recovery_totals
    ADD CONSTRAINT sampler_native_recovery_totals_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.sampler_nested_execution
    ADD CONSTRAINT sampler_nested_execution_pkey PRIMARY KEY (intent_id);

ALTER TABLE ONLY public.sampler_notification
    ADD CONSTRAINT sampler_notification_pkey PRIMARY KEY (conversation_id, sequence);

ALTER TABLE ONLY public.sampler_process
    ADD CONSTRAINT sampler_process_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_pkey PRIMARY KEY (intent_id);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_predecessor_id_key UNIQUE (predecessor_id);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_step_id_attempt_no_key UNIQUE (step_id, attempt_no);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_step_id_intent_id_key UNIQUE (step_id, intent_id);

ALTER TABLE ONLY public.sampler_request_recipe
    ADD CONSTRAINT sampler_request_recipe_pkey PRIMARY KEY (step_id, recipe_id);

ALTER TABLE ONLY public.sampler_session
    ADD CONSTRAINT sampler_session_conversation_id_key UNIQUE (conversation_id);

ALTER TABLE ONLY public.sampler_session
    ADD CONSTRAINT sampler_session_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sampler_tool_call
    ADD CONSTRAINT sampler_tool_call_pkey PRIMARY KEY (conversation_id, call_id);

ALTER TABLE ONLY public.sampler_tool_dispatch
    ADD CONSTRAINT sampler_tool_dispatch_intent_id_key UNIQUE (intent_id);

ALTER TABLE ONLY public.sampler_tool_dispatch
    ADD CONSTRAINT sampler_tool_dispatch_pkey PRIMARY KEY (conversation_id, call_id);

ALTER TABLE ONLY public.sampler_tool_output
    ADD CONSTRAINT sampler_tool_output_pkey PRIMARY KEY (conversation_id, call_id, source_record);

ALTER TABLE ONLY public.sampler_transcript_record
    ADD CONSTRAINT sampler_transcript_record_pkey PRIMARY KEY (conversation_id, sequence);

CREATE INDEX sampler_cell_live_conversation_idx ON public.sampler_cell USING btree (conversation_id, id) INCLUDE (generation) WHERE ((status)::text = 'live'::text);

CREATE INDEX sampler_command_queue_idx ON public.sampler_command USING btree (session_id, admission) WHERE (outcome = 1);

CREATE INDEX sampler_intent_raw_unresolved_idx ON public.sampler_intent USING btree (conversation_id) WHERE (result_json IS NULL);

CREATE INDEX sampler_interrupt_raw_pending_idx ON public.sampler_interrupt USING btree (conversation_id, generation) WHERE (result_json IS NULL);

CREATE INDEX sampler_model_step_command_idx ON public.sampler_model_step USING btree (conversation_id, command_id);

CREATE INDEX sampler_nested_execution_cell_idx ON public.sampler_nested_execution USING btree (conversation_id, generation, cell_id);

CREATE INDEX sampler_process_blocking_cause_idx ON public.sampler_process USING btree (conversation_id, id) WHERE ((status)::text <> ALL (ARRAY[('exited'::character varying)::text, ('exited_unread'::character varying)::text, ('abandoned'::character varying)::text]));

CREATE UNIQUE INDEX sampler_process_model_session_idx ON public.sampler_process USING btree (conversation_id, model_session_id) WHERE ((model_session_id IS NOT NULL) AND ((status)::text <> 'exited'::text));

CREATE INDEX sampler_process_snapshot_idx ON public.sampler_process USING btree (conversation_id) WHERE ((status)::text <> ALL (ARRAY[('exited'::character varying)::text, ('abandoned'::character varying)::text]));

CREATE INDEX sampler_provider_attempt_latest_idx ON public.sampler_provider_attempt USING btree (conversation_id, request_position DESC) WHERE (request_position IS NOT NULL);

CREATE INDEX sampler_session_blocked ON public.sampler_session USING btree (blocked) WHERE blocked;

CREATE INDEX sampler_session_waiting_native_recovery ON public.sampler_session USING btree (native_recovery_waiting_since) WHERE awaiting_native_recovery_turn;

CREATE UNIQUE INDEX sampler_tool_dispatch_origin_idx ON public.sampler_tool_dispatch USING btree (conversation_id, generation, cell_id) WHERE starts_cell;

CREATE TRIGGER enqueue_executor_selection AFTER INSERT ON public.sampler_executor_selection REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION public.enqueue_executor_selection();

CREATE TRIGGER sampler_activity_cell AFTER INSERT OR DELETE OR UPDATE OF status ON public.sampler_cell FOR EACH ROW EXECUTE FUNCTION public.notify_sampler_activity();

CREATE TRIGGER sampler_activity_intent AFTER INSERT OR DELETE OR UPDATE OF result_json, effect_kind ON public.sampler_intent FOR EACH ROW EXECUTE FUNCTION public.notify_sampler_activity();

CREATE TRIGGER sampler_activity_membership AFTER INSERT OR DELETE ON public.sampler_session FOR EACH ROW EXECUTE FUNCTION public.notify_sampler_activity();

CREATE TRIGGER sampler_activity_pending AFTER UPDATE OF pending_intent_id, pending_intent_kind ON public.sampler_conversation FOR EACH ROW WHEN (((old.pending_intent_id IS DISTINCT FROM new.pending_intent_id) OR (old.pending_intent_kind IS DISTINCT FROM new.pending_intent_kind))) EXECUTE FUNCTION public.notify_sampler_activity();

CREATE TRIGGER sampler_activity_process AFTER INSERT OR DELETE ON public.sampler_process FOR EACH ROW EXECUTE FUNCTION public.notify_sampler_activity();

CREATE TRIGGER sampler_activity_process_status AFTER UPDATE OF status ON public.sampler_process FOR EACH ROW WHEN (((old.status)::text IS DISTINCT FROM (new.status)::text)) EXECUTE FUNCTION public.notify_sampler_activity();

CREATE TRIGGER sampler_activity_queue AFTER INSERT OR DELETE OR UPDATE OF outcome, session_id, id ON public.sampler_command FOR EACH ROW EXECUTE FUNCTION public.notify_sampler_activity();

CREATE TRIGGER sampler_activity_status AFTER UPDATE ON public.sampler_session FOR EACH ROW WHEN ((((((((((old.id)::text IS DISTINCT FROM (new.id)::text) OR (old.conversation_id IS DISTINCT FROM new.conversation_id)) OR (old.service_spiffe_id IS DISTINCT FROM new.service_spiffe_id)) OR ((old.active_turn)::text IS DISTINCT FROM (new.active_turn)::text)) OR ((old.active_command)::text IS DISTINCT FROM (new.active_command)::text)) OR (old.setup_state IS DISTINCT FROM new.setup_state)) OR (old.blocked IS DISTINCT FROM new.blocked)) OR ((old.blocked_reason)::text IS DISTINCT FROM (new.blocked_reason)::text))) EXECUTE FUNCTION public.notify_sampler_activity();

CREATE CONSTRAINT TRIGGER sampler_attempt_detached AFTER DELETE OR UPDATE OF intent_id ON public.sampler_provider_attempt DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.sampler_require_provider_attempt();

CREATE TRIGGER sampler_check_attempt_step BEFORE INSERT OR UPDATE OF step_id, intent_id, conversation_id, attempt_no ON public.sampler_provider_attempt FOR EACH ROW EXECUTE FUNCTION public.sampler_check_attempt_budget();

CREATE TRIGGER sampler_command_wakeup AFTER INSERT ON public.sampler_command FOR EACH ROW EXECUTE FUNCTION public.notify_sampler_turn();

CREATE CONSTRAINT TRIGGER sampler_effect_kind_matches_attempt AFTER UPDATE OF id, conversation_id, effect_kind ON public.sampler_intent DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.sampler_require_provider_attempt();

CREATE CONSTRAINT TRIGGER sampler_input_recipe_deleted AFTER DELETE ON public.sampler_provider_attempt DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN ((old.recipe_id IS NOT NULL)) EXECUTE FUNCTION public.sampler_require_provider_input();

CREATE CONSTRAINT TRIGGER sampler_input_recipe_detached AFTER UPDATE OF intent_id, recipe_id ON public.sampler_provider_attempt DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (((old.recipe_id IS NOT NULL) AND ((new.recipe_id IS NULL) OR (new.intent_id <> old.intent_id)))) EXECUTE FUNCTION public.sampler_require_provider_input();

CREATE CONSTRAINT TRIGGER sampler_intent_input_needs_recipe AFTER INSERT OR UPDATE OF request_json, id ON public.sampler_intent DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN ((new.request_json IS NULL)) EXECUTE FUNCTION public.sampler_require_provider_input();

CREATE CONSTRAINT TRIGGER sampler_intent_requires_attempt AFTER INSERT ON public.sampler_intent DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN ((new.effect_kind = ANY (ARRAY['sampling'::text, 'compaction'::text]))) EXECUTE FUNCTION public.sampler_require_provider_attempt();

CREATE TRIGGER sampler_interrupt_wakeup AFTER INSERT ON public.sampler_interrupt FOR EACH ROW EXECUTE FUNCTION public.notify_sampler_turn();

CREATE TRIGGER sampler_publish_transcript AFTER INSERT OR UPDATE OF transcript_context_id ON public.sampler_conversation FOR EACH ROW EXECUTE FUNCTION public.sampler_publish_transcript();

CREATE TRIGGER sampler_stamp_native_recovery_wait BEFORE UPDATE OF awaiting_native_recovery_turn ON public.sampler_session FOR EACH ROW WHEN ((old.awaiting_native_recovery_turn IS DISTINCT FROM new.awaiting_native_recovery_turn)) EXECUTE FUNCTION public.sampler_stamp_native_recovery_wait();

CREATE TRIGGER sampler_step_budget_floor BEFORE UPDATE OF budget ON public.sampler_model_step FOR EACH ROW EXECUTE FUNCTION public.sampler_check_attempt_budget();

CREATE TRIGGER set_block_metadata BEFORE INSERT OR UPDATE OF payload, block_format, uncompressed_bytes ON public.sampler_event_block FOR EACH ROW EXECUTE FUNCTION public.sampler_event_block_set_metadata();

ALTER TABLE ONLY public.sampler_cell
    ADD CONSTRAINT sampler_cell_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_command
    ADD CONSTRAINT sampler_command_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sampler_session(id);

ALTER TABLE ONLY public.sampler_compaction_adoption
    ADD CONSTRAINT sampler_compaction_adoption_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_compaction_adoption
    ADD CONSTRAINT sampler_compaction_adoption_intent_id_fkey FOREIGN KEY (intent_id) REFERENCES public.sampler_intent(id);

ALTER TABLE ONLY public.sampler_compaction_adoption
    ADD CONSTRAINT sampler_compaction_adoption_replacement_context_id_fkey FOREIGN KEY (replacement_context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_compaction_adoption
    ADD CONSTRAINT sampler_compaction_adoption_source_context_id_fkey FOREIGN KEY (source_context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_compaction_adoption
    ADD CONSTRAINT sampler_compaction_adoption_transcript_context_id_fkey FOREIGN KEY (transcript_context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_context
    ADD CONSTRAINT sampler_context_content_id_fkey FOREIGN KEY (content_id) REFERENCES public.sampler_content(id);

ALTER TABLE ONLY public.sampler_context
    ADD CONSTRAINT sampler_context_parent_id_fkey FOREIGN KEY (parent_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_conversation
    ADD CONSTRAINT sampler_conversation_active_context_id_fkey FOREIGN KEY (active_context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_conversation
    ADD CONSTRAINT sampler_conversation_id_current_adoption_id_fkey FOREIGN KEY (id, current_adoption_id) REFERENCES public.sampler_compaction_adoption(conversation_id, intent_id);

ALTER TABLE ONLY public.sampler_conversation
    ADD CONSTRAINT sampler_conversation_pending_intent_fk FOREIGN KEY (pending_intent_id) REFERENCES public.sampler_intent(id);

ALTER TABLE ONLY public.sampler_conversation
    ADD CONSTRAINT sampler_conversation_transcript_context_id_fkey FOREIGN KEY (transcript_context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_event_block
    ADD CONSTRAINT sampler_event_block_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sampler_session(id);

ALTER TABLE ONLY public.sampler_event
    ADD CONSTRAINT sampler_event_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sampler_session(id);

ALTER TABLE ONLY public.sampler_executor_selection
    ADD CONSTRAINT sampler_executor_selection_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sampler_session(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.sampler_export_checkpoint
    ADD CONSTRAINT sampler_export_checkpoint_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sampler_session(id);

ALTER TABLE ONLY public.sampler_intent
    ADD CONSTRAINT sampler_intent_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_intent_source
    ADD CONSTRAINT sampler_intent_source_intent_id_fkey FOREIGN KEY (intent_id) REFERENCES public.sampler_intent(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.sampler_intent_started_item
    ADD CONSTRAINT sampler_intent_started_item_intent_id_fkey FOREIGN KEY (intent_id) REFERENCES public.sampler_intent(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.sampler_interrupt
    ADD CONSTRAINT sampler_interrupt_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_journal_protection
    ADD CONSTRAINT sampler_journal_protection_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sampler_session(id);

ALTER TABLE ONLY public.sampler_model_step
    ADD CONSTRAINT sampler_model_step_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_model_step
    ADD CONSTRAINT sampler_model_step_step_id_fkey FOREIGN KEY (step_id) REFERENCES public.sampler_intent(id);

ALTER TABLE ONLY public.sampler_nested_execution
    ADD CONSTRAINT sampler_nested_execution_intent_id_conversation_id_generat_fkey FOREIGN KEY (intent_id, conversation_id, generation) REFERENCES public.sampler_intent(id, conversation_id, generation);

ALTER TABLE ONLY public.sampler_notification
    ADD CONSTRAINT sampler_notification_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_process
    ADD CONSTRAINT sampler_process_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_intent_id_fkey FOREIGN KEY (intent_id) REFERENCES public.sampler_intent(id);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_step_id_conversation_id_fkey FOREIGN KEY (step_id, conversation_id) REFERENCES public.sampler_model_step(step_id, conversation_id);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_step_id_predecessor_id_fkey FOREIGN KEY (step_id, predecessor_id) REFERENCES public.sampler_provider_attempt(step_id, intent_id);

ALTER TABLE ONLY public.sampler_provider_attempt
    ADD CONSTRAINT sampler_provider_attempt_step_id_recipe_id_fkey FOREIGN KEY (step_id, recipe_id) REFERENCES public.sampler_request_recipe(step_id, recipe_id);

ALTER TABLE ONLY public.sampler_request_recipe
    ADD CONSTRAINT sampler_request_recipe_context_id_fkey FOREIGN KEY (context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_request_recipe
    ADD CONSTRAINT sampler_request_recipe_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES public.sampler_content(id);

ALTER TABLE ONLY public.sampler_request_recipe
    ADD CONSTRAINT sampler_request_recipe_source_context_id_fkey FOREIGN KEY (source_context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_request_recipe
    ADD CONSTRAINT sampler_request_recipe_step_id_fkey FOREIGN KEY (step_id) REFERENCES public.sampler_model_step(step_id);

ALTER TABLE ONLY public.sampler_session
    ADD CONSTRAINT sampler_session_active_command_fk FOREIGN KEY (id, active_command) REFERENCES public.sampler_command(session_id, id);

ALTER TABLE ONLY public.sampler_session
    ADD CONSTRAINT sampler_session_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id);

ALTER TABLE ONLY public.sampler_tool_call
    ADD CONSTRAINT sampler_tool_call_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.sampler_tool_call
    ADD CONSTRAINT sampler_tool_call_transcript_fk FOREIGN KEY (conversation_id, source_record) REFERENCES public.sampler_transcript_record(conversation_id, sequence) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY public.sampler_tool_dispatch
    ADD CONSTRAINT sampler_tool_dispatch_cell_id_conversation_id_generation_fkey FOREIGN KEY (cell_id, conversation_id, generation) REFERENCES public.sampler_cell(id, conversation_id, generation);

ALTER TABLE ONLY public.sampler_tool_dispatch
    ADD CONSTRAINT sampler_tool_dispatch_conversation_id_call_id_fkey FOREIGN KEY (conversation_id, call_id) REFERENCES public.sampler_tool_call(conversation_id, call_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.sampler_tool_dispatch
    ADD CONSTRAINT sampler_tool_dispatch_intent_id_conversation_id_generation_fkey FOREIGN KEY (intent_id, conversation_id, generation) REFERENCES public.sampler_intent(id, conversation_id, generation);

ALTER TABLE ONLY public.sampler_tool_output
    ADD CONSTRAINT sampler_tool_output_call_fk FOREIGN KEY (conversation_id, call_id) REFERENCES public.sampler_tool_call(conversation_id, call_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.sampler_tool_output
    ADD CONSTRAINT sampler_tool_output_transcript_fk FOREIGN KEY (conversation_id, source_record) REFERENCES public.sampler_transcript_record(conversation_id, sequence) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY public.sampler_transcript_record
    ADD CONSTRAINT sampler_transcript_record_context_id_fkey FOREIGN KEY (context_id) REFERENCES public.sampler_context(id);

ALTER TABLE ONLY public.sampler_transcript_record
    ADD CONSTRAINT sampler_transcript_record_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES public.sampler_conversation(id) ON DELETE CASCADE;
