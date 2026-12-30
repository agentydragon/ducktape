-- +goose Up
-- Databases already at this version skip the baseline. It builds only empty ones and never upgrades an older one.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM central_sampler_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('central_sampler_goose_version', 'central_sampler_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'central_sampler v88 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

-- Shaped by agentplane/postgres/background/table.sql.
CREATE TABLE central_sampler_background_migration (
    name text PRIMARY KEY,
    cursor json,
    pass integer NOT NULL DEFAULT 1 CHECK (pass > 0),
    rows_done bigint NOT NULL DEFAULT 0 CHECK (rows_done >= 0),
    pass_skipped bigint NOT NULL DEFAULT 0 CHECK (pass_skipped >= 0),
    finished_at timestamptz,
    last_error text,
    holder uuid,
    lease_until timestamptz,
    generation bigint NOT NULL DEFAULT 0
);

CREATE TABLE sampler_content (
    id text PRIMARY KEY,
    kind text NOT NULL,
    payload bytea NOT NULL
);

-- Conversation records, each linked to the one before it. Conversations can share a prefix.
CREATE TABLE sampler_context (
    id text PRIMARY KEY,
    api text NOT NULL CHECK (api IN ('responses', 'anthropic_messages', 'chat_completions')),
    parent_id text REFERENCES sampler_context,
    content_id text NOT NULL REFERENCES sampler_content,
    item_count bigint NOT NULL CHECK (item_count > 0)
);

-- pending_intent_id and current_adoption_id point at tables that reference this one; their keys are added below.
CREATE TABLE sampler_conversation (
    id uuid PRIMARY KEY,
    generation integer NOT NULL DEFAULT 0,
    owner uuid,
    lease_until timestamptz,
    stopped boolean NOT NULL DEFAULT false,
    executor_session varchar,
    instructions text,
    context_tokens integer,
    executor_shell varchar,
    code_session_epoch integer NOT NULL DEFAULT 0,
    code_host_instance uuid,
    api text NOT NULL CHECK (api IN ('responses', 'anthropic_messages', 'chat_completions')),
    transcript_context_id text REFERENCES sampler_context,
    active_context_id text REFERENCES sampler_context,
    environment_context json,
    pending_intent_id uuid,
    pending_intent_kind text,
    transcript_control json,
    active_control json,
    current_adoption_id uuid,
    CONSTRAINT sampler_conversation_pending_intent_check CHECK (
        (pending_intent_id IS NULL AND pending_intent_kind IS NULL)
        OR (pending_intent_id IS NOT NULL AND pending_intent_kind IS NOT NULL
            AND pending_intent_kind IN ('cell', 'sampling', 'compaction', 'interrupt')))
);

-- The conversation's records in order: an index of the chain ending at transcript_context_id.
CREATE TABLE sampler_transcript_record (
    conversation_id uuid REFERENCES sampler_conversation ON DELETE CASCADE,
    sequence bigint CHECK (sequence > 0),
    context_id text NOT NULL REFERENCES sampler_context,
    PRIMARY KEY (conversation_id, sequence)
);

-- Walks only the records appended since prior, and refuses a head that does not extend it.
-- +goose StatementBegin
CREATE FUNCTION sampler_index_transcript(cid uuid, style text, head text, prior text) RETURNS void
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
CREATE FUNCTION sampler_publish_transcript() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.transcript_context_id IS DISTINCT FROM OLD.transcript_context_id THEN
        PERFORM sampler_index_transcript(NEW.id, NEW.api, NEW.transcript_context_id, OLD.transcript_context_id);
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_publish_transcript AFTER INSERT OR UPDATE OF transcript_context_id ON sampler_conversation
    FOR EACH ROW EXECUTE FUNCTION sampler_publish_transcript();

-- active_command points at sampler_command, which references this table; its key is added below.
CREATE TABLE sampler_session (
    id varchar PRIMARY KEY,
    conversation_id uuid NOT NULL UNIQUE REFERENCES sampler_conversation,
    configuration bytea NOT NULL,
    model varchar NOT NULL,
    effort varchar NOT NULL,
    source_id varchar NOT NULL,
    cursor integer NOT NULL DEFAULT 0,
    active_turn varchar,
    active_command varchar,
    workspace_prepared boolean NOT NULL DEFAULT false,
    setup_state integer NOT NULL DEFAULT 1,
    setup_started boolean NOT NULL DEFAULT false,
    blocked boolean NOT NULL DEFAULT false,
    blocked_reason varchar,
    service_spiffe_id text NOT NULL,
    awaiting_native_recovery_turn boolean NOT NULL DEFAULT false,
    native_recovery_waiting_since timestamptz,
    CONSTRAINT sampler_session_service_owner CHECK (service_spiffe_id LIKE 'spiffe://agentplane/%')
);

CREATE INDEX sampler_session_blocked ON sampler_session (blocked) WHERE blocked;
CREATE INDEX sampler_session_waiting_native_recovery ON sampler_session (native_recovery_waiting_since)
    WHERE awaiting_native_recovery_turn;

-- +goose StatementBegin
CREATE FUNCTION sampler_stamp_native_recovery_wait() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.native_recovery_waiting_since := CASE WHEN NEW.awaiting_native_recovery_turn THEN statement_timestamp() END;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_stamp_native_recovery_wait BEFORE UPDATE OF awaiting_native_recovery_turn ON sampler_session
    FOR EACH ROW WHEN (OLD.awaiting_native_recovery_turn IS DISTINCT FROM NEW.awaiting_native_recovery_turn)
    EXECUTE FUNCTION sampler_stamp_native_recovery_wait();

CREATE TABLE sampler_native_recovery_totals (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    recoveries bigint NOT NULL DEFAULT 0,
    abandoned_intents bigint NOT NULL DEFAULT 0,
    abandoned_cells bigint NOT NULL DEFAULT 0,
    abandoned_processes bigint NOT NULL DEFAULT 0,
    successful_turns bigint NOT NULL DEFAULT 0,
    repeated_recoveries bigint NOT NULL DEFAULT 0
);
INSERT INTO sampler_native_recovery_totals DEFAULT VALUES;

CREATE TABLE sampler_command (
    session_id varchar REFERENCES sampler_session,
    id varchar,
    payload bytea NOT NULL,
    admission integer NOT NULL,
    outcome integer NOT NULL,
    failure_reason varchar,
    admission_origin_source_id text NOT NULL,
    admission_event_at_seconds bigint NOT NULL,
    admission_event_at_nanos integer NOT NULL,
    PRIMARY KEY (session_id, id),
    -- The seconds are protobuf Timestamp's range, years 1 to 9999.
    CONSTRAINT sampler_command_admission_valid CHECK (admission > 0 AND admission_origin_source_id <> ''
        AND admission_event_at_seconds BETWEEN -62135596800 AND 253402300799
        AND admission_event_at_nanos BETWEEN 0 AND 999999999)
);

CREATE INDEX sampler_command_queue_idx ON sampler_command (session_id, admission) WHERE outcome = 1;

ALTER TABLE sampler_session ADD CONSTRAINT sampler_session_active_command_fk
    FOREIGN KEY (id, active_command) REFERENCES sampler_command;

CREATE TABLE sampler_interrupt (
    id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES sampler_conversation,
    generation integer NOT NULL,
    target_turn varchar,
    result_json json
);

CREATE INDEX sampler_interrupt_raw_pending_idx ON sampler_interrupt (conversation_id, generation)
    WHERE result_json IS NULL;

-- +goose StatementBegin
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
-- +goose StatementEnd

CREATE TRIGGER sampler_command_wakeup AFTER INSERT ON sampler_command
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_turn();
CREATE TRIGGER sampler_interrupt_wakeup AFTER INSERT ON sampler_interrupt
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_turn();

CREATE TABLE sampler_event (
    session_id varchar REFERENCES sampler_session,
    sequence integer,
    entry bytea NOT NULL,
    PRIMARY KEY (session_id, sequence)
);

CREATE TABLE sampler_event_block (
    session_id varchar REFERENCES sampler_session,
    first_sequence integer CHECK (first_sequence > 0),
    last_sequence integer NOT NULL,
    payload bytea NOT NULL,
    block_format text,
    uncompressed_bytes bigint,
    PRIMARY KEY (session_id, first_sequence),
    CONSTRAINT sampler_event_block_range_check
        CHECK (last_sequence >= first_sequence AND last_sequence - first_sequence < 256)
);

-- A block starts with "APB", a version byte and its uncompressed size as a big-endian uint32.
-- +goose StatementBegin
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
            RAISE EXCEPTION 'expected APB v1 event block' USING ERRCODE = '23514';
        END IF;
        RETURN NEW;
    END $$;
-- +goose StatementEnd

CREATE TRIGGER set_block_metadata BEFORE INSERT OR UPDATE OF payload, block_format, uncompressed_bytes ON sampler_event_block
    FOR EACH ROW EXECUTE FUNCTION sampler_event_block_set_metadata();

CREATE TABLE sampler_export_checkpoint (
    session_id varchar REFERENCES sampler_session,
    destination varchar,
    cursor integer NOT NULL,
    PRIMARY KEY (session_id, destination)
);

CREATE TABLE sampler_journal_protection (
    session_id varchar PRIMARY KEY REFERENCES sampler_session,
    destination varchar NOT NULL CHECK (destination <> ''),
    store_id uuid NOT NULL CHECK (store_id <> '00000000-0000-0000-0000-000000000000'),
    verified_through integer NOT NULL,
    reclaimed_through integer NOT NULL DEFAULT 0,
    writer_service_uri text NOT NULL CHECK (writer_service_uri <> ''),
    binding bytea NOT NULL CHECK (octet_length(binding) > 0),
    CHECK (0 <= reclaimed_through AND reclaimed_through <= verified_through)
);

-- An intent holds its own request, or takes it from its provider attempt's recipe.
CREATE TABLE sampler_intent (
    id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES sampler_conversation,
    generation integer NOT NULL,
    dispatch_turn_id varchar,
    dispatch_sequence integer,
    request_json json,
    result_json json,
    effect_kind text CHECK (
        effect_kind IN ('cell', 'sampling', 'compaction', 'interrupt', 'tool', 'executor', 'interrupt_process')),
    -- Executor intents use agentplane.sampler.internal.executorintent.Request and Result, or JSON in older rows.
    request_proto bytea,
    result_proto bytea,
    CONSTRAINT sampler_intent_id_conversation_generation_key UNIQUE (id, conversation_id, generation),
    CONSTRAINT sampler_intent_dispatch_projection_check CHECK (
        (dispatch_turn_id IS NULL AND dispatch_sequence IS NULL)
        OR (dispatch_turn_id IS NOT NULL AND dispatch_sequence IS NOT NULL AND dispatch_sequence > 0)),
    CONSTRAINT sampler_intent_effect_input_check CHECK (effect_kind IS NOT NULL
        AND (request_json IS NOT NULL OR request_proto IS NOT NULL OR effect_kind IN ('sampling', 'compaction'))),
    CONSTRAINT sampler_intent_one_request_check CHECK (request_json IS NULL OR request_proto IS NULL),
    CONSTRAINT sampler_intent_one_result_check CHECK (result_json IS NULL OR result_proto IS NULL)
);

CREATE INDEX sampler_intent_unresolved_idx ON sampler_intent (conversation_id)
    WHERE result_json IS NULL AND result_proto IS NULL;

ALTER TABLE sampler_conversation ADD CONSTRAINT sampler_conversation_pending_intent_fk
    FOREIGN KEY (pending_intent_id) REFERENCES sampler_intent;

CREATE TABLE sampler_intent_source (
    intent_id uuid REFERENCES sampler_intent ON DELETE CASCADE,
    source_sequence integer CHECK (source_sequence > 0),
    PRIMARY KEY (intent_id, source_sequence)
);

CREATE TABLE sampler_intent_started_item (
    intent_id uuid REFERENCES sampler_intent ON DELETE CASCADE,
    item_id varchar,
    PRIMARY KEY (intent_id, item_id)
);

-- One step is one sampling or compaction. Its retries share a budget; its ID is its first attempt's intent.
CREATE TABLE sampler_model_step (
    step_id uuid PRIMARY KEY REFERENCES sampler_intent,
    conversation_id uuid NOT NULL REFERENCES sampler_conversation,
    command_id varchar,
    kind text NOT NULL CHECK (kind IN ('sampling', 'compaction')),
    budget smallint NOT NULL CHECK (budget > 0),
    UNIQUE (step_id, conversation_id)
);

CREATE INDEX sampler_model_step_command_idx ON sampler_model_step (conversation_id, command_id);

-- A frozen provider request. Retries that send the same request share one.
CREATE TABLE sampler_request_recipe (
    step_id uuid REFERENCES sampler_model_step,
    recipe_id uuid,
    request_json json NOT NULL,
    context_id text REFERENCES sampler_context,
    profile_id text NOT NULL REFERENCES sampler_content,
    source_context_id text REFERENCES sampler_context,
    projection_key text NOT NULL,
    prefix_ids text[] NOT NULL,
    suffix_ids text[] NOT NULL,
    api text NOT NULL,
    connection text NOT NULL,
    provider_model text NOT NULL,
    url text NOT NULL,
    PRIMARY KEY (step_id, recipe_id)
);

CREATE SEQUENCE sampler_provider_request_position_seq;

CREATE TABLE sampler_provider_attempt (
    intent_id uuid PRIMARY KEY REFERENCES sampler_intent,
    step_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    attempt_no smallint NOT NULL CHECK (attempt_no > 0),
    predecessor_id uuid UNIQUE,
    recipe_id uuid,
    request_position bigint,
    lease_until timestamptz NOT NULL,
    retry_not_before timestamptz,
    result_status text,
    has_result_status boolean,
    failure_class text,
    retry_suppression text,
    has_retry_suppression boolean,
    capacity_retry_until timestamptz,
    budget_at_retry smallint,
    UNIQUE (step_id, attempt_no),
    UNIQUE (step_id, intent_id),
    FOREIGN KEY (step_id, conversation_id) REFERENCES sampler_model_step (step_id, conversation_id),
    FOREIGN KEY (step_id, predecessor_id) REFERENCES sampler_provider_attempt (step_id, intent_id),
    FOREIGN KEY (step_id, recipe_id) REFERENCES sampler_request_recipe,
    CHECK ((recipe_id IS NULL) = (request_position IS NULL)),
    CHECK ((attempt_no = 1 AND intent_id = step_id AND predecessor_id IS NULL)
        OR (attempt_no > 1 AND predecessor_id IS NOT NULL))
);

CREATE INDEX sampler_provider_attempt_latest_idx ON sampler_provider_attempt (conversation_id, request_position DESC)
    WHERE request_position IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION sampler_check_attempt_budget() RETURNS trigger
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

CREATE TRIGGER sampler_step_budget_floor BEFORE UPDATE OF budget ON sampler_model_step
    FOR EACH ROW EXECUTE FUNCTION sampler_check_attempt_budget();
CREATE TRIGGER sampler_check_attempt_step
    BEFORE INSERT OR UPDATE OF step_id, intent_id, conversation_id, attempt_no ON sampler_provider_attempt
    FOR EACH ROW EXECUTE FUNCTION sampler_check_attempt_budget();

-- Deferred, because a transaction inserts the intent before its attempt.
-- +goose StatementBegin
CREATE FUNCTION sampler_require_provider_attempt() RETURNS trigger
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

CREATE CONSTRAINT TRIGGER sampler_intent_requires_attempt AFTER INSERT ON sampler_intent
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.effect_kind IN ('sampling', 'compaction'))
    EXECUTE FUNCTION sampler_require_provider_attempt();
CREATE CONSTRAINT TRIGGER sampler_effect_kind_matches_attempt AFTER UPDATE OF id, conversation_id, effect_kind ON sampler_intent
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION sampler_require_provider_attempt();
CREATE CONSTRAINT TRIGGER sampler_attempt_detached AFTER DELETE OR UPDATE OF intent_id ON sampler_provider_attempt
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION sampler_require_provider_attempt();

-- +goose StatementBegin
CREATE FUNCTION sampler_require_provider_input() RETURNS trigger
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
        WHERE i.id = intent AND i.request_json IS NULL AND i.request_proto IS NULL AND a.recipe_id IS NULL
    ) THEN
        RAISE check_violation USING MESSAGE = 'a sampler intent without its own input requires a frozen recipe';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER sampler_intent_input_needs_recipe AFTER INSERT OR UPDATE OF request_json, request_proto, id ON sampler_intent
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.request_json IS NULL AND NEW.request_proto IS NULL)
    EXECUTE FUNCTION sampler_require_provider_input();
CREATE CONSTRAINT TRIGGER sampler_input_recipe_deleted AFTER DELETE ON sampler_provider_attempt
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.recipe_id IS NOT NULL)
    EXECUTE FUNCTION sampler_require_provider_input();
CREATE CONSTRAINT TRIGGER sampler_input_recipe_detached AFTER UPDATE OF intent_id, recipe_id ON sampler_provider_attempt
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
    WHEN (OLD.recipe_id IS NOT NULL AND (NEW.recipe_id IS NULL OR NEW.intent_id <> OLD.intent_id))
    EXECUTE FUNCTION sampler_require_provider_input();

-- The predecessor's recipe, if this attempt would send the same request.
-- +goose StatementBegin
CREATE FUNCTION sampler_matching_provider_recipe(
    predecessor uuid, input json, context text, profile text, source_context text, projection text,
    prefix text[], suffix text[]
) RETURNS uuid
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
CREATE FUNCTION sampler_begin_provider_attempt(
    intent uuid, conversation uuid, generation integer, kind text, input json,
    step uuid, attempt smallint, budget smallint, lease_seconds double precision, predecessor uuid, command varchar,
    context text, profile text, source_context text, projection text, prefix text[], suffix text[],
    route_api text, route_connection text, route_model text, route_url text
) RETURNS void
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

CREATE TABLE sampler_compaction_adoption (
    conversation_id uuid REFERENCES sampler_conversation,
    intent_id uuid REFERENCES sampler_intent,
    source_context_id text REFERENCES sampler_context,
    replacement_context_id text NOT NULL REFERENCES sampler_context,
    transcript_sequence bigint NOT NULL CHECK (transcript_sequence >= 0),
    transcript_context_id text REFERENCES sampler_context,
    turn_complete boolean NOT NULL,
    PRIMARY KEY (conversation_id, intent_id),
    CHECK ((transcript_sequence = 0) = (transcript_context_id IS NULL))
);

ALTER TABLE sampler_conversation ADD FOREIGN KEY (id, current_adoption_id) REFERENCES sampler_compaction_adoption;

CREATE TABLE sampler_cell (
    id varchar,
    conversation_id uuid REFERENCES sampler_conversation,
    generation integer,
    status varchar NOT NULL CHECK (status IN ('live', 'completed', 'terminated', 'abandoned')),
    PRIMARY KEY (id, conversation_id, generation)
);

CREATE INDEX sampler_cell_live_conversation_idx ON sampler_cell (conversation_id, id) INCLUDE (generation)
    WHERE status = 'live';

CREATE TABLE sampler_notification (
    conversation_id uuid REFERENCES sampler_conversation,
    sequence bigint GENERATED ALWAYS AS IDENTITY,
    call_id varchar NOT NULL,
    cell_id varchar NOT NULL,
    text text NOT NULL,
    PRIMARY KEY (conversation_id, sequence)
);

CREATE TABLE sampler_process (
    id varchar PRIMARY KEY,
    conversation_id uuid NOT NULL REFERENCES sampler_conversation,
    generation integer NOT NULL,
    after_seq integer,
    status varchar NOT NULL
        CHECK (status IN ('starting', 'running', 'exited', 'exited_unread', 'abandoned', 'unknown')),
    tty boolean NOT NULL,
    exit_code integer,
    buffered_output bytea NOT NULL DEFAULT '',
    model_session_id integer,
    omitted_bytes bigint NOT NULL DEFAULT 0
);

CREATE INDEX sampler_process_blocking_cause_idx ON sampler_process (conversation_id, id)
    WHERE status NOT IN ('exited', 'exited_unread', 'abandoned');
CREATE INDEX sampler_process_snapshot_idx ON sampler_process (conversation_id)
    WHERE status NOT IN ('exited', 'abandoned');
CREATE UNIQUE INDEX sampler_process_model_session_idx ON sampler_process (conversation_id, model_session_id)
    WHERE model_session_id IS NOT NULL AND status <> 'exited';

-- A tool call is indexed before the transaction publishes the transcript record it came from.
CREATE TABLE sampler_tool_call (
    conversation_id uuid REFERENCES sampler_conversation ON DELETE CASCADE,
    call_id bytea CHECK (octet_length(call_id) BETWEEN 1 AND 256),
    encoding text NOT NULL CHECK (encoding IN ('freeform', 'json')),
    source_record bigint NOT NULL CHECK (source_record > 0),
    PRIMARY KEY (conversation_id, call_id),
    CONSTRAINT sampler_tool_call_transcript_fk FOREIGN KEY (conversation_id, source_record)
        REFERENCES sampler_transcript_record DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE sampler_tool_output (
    conversation_id uuid,
    call_id bytea,
    source_record bigint CHECK (source_record > 0),
    output_kind text NOT NULL CHECK (output_kind IN ('result', 'notification')),
    PRIMARY KEY (conversation_id, call_id, source_record),
    CONSTRAINT sampler_tool_output_call_fk FOREIGN KEY (conversation_id, call_id)
        REFERENCES sampler_tool_call ON DELETE CASCADE,
    CONSTRAINT sampler_tool_output_transcript_fk FOREIGN KEY (conversation_id, source_record)
        REFERENCES sampler_transcript_record DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE sampler_tool_dispatch (
    conversation_id uuid,
    call_id bytea,
    intent_id uuid NOT NULL UNIQUE,
    generation integer NOT NULL,
    cell_id varchar,
    starts_cell boolean NOT NULL DEFAULT false,
    PRIMARY KEY (conversation_id, call_id),
    FOREIGN KEY (conversation_id, call_id) REFERENCES sampler_tool_call ON DELETE CASCADE,
    FOREIGN KEY (intent_id, conversation_id, generation) REFERENCES sampler_intent (id, conversation_id, generation),
    FOREIGN KEY (cell_id, conversation_id, generation) REFERENCES sampler_cell,
    CHECK (NOT starts_cell OR cell_id IS NOT NULL)
);

CREATE UNIQUE INDEX sampler_tool_dispatch_origin_idx ON sampler_tool_dispatch (conversation_id, generation, cell_id)
    WHERE starts_cell;

-- An effect started by code running in a cell.
CREATE TABLE sampler_nested_execution (
    intent_id uuid PRIMARY KEY,
    conversation_id uuid NOT NULL,
    generation integer NOT NULL,
    cell_id varchar NOT NULL CHECK (cell_id <> ''),
    FOREIGN KEY (intent_id, conversation_id, generation) REFERENCES sampler_intent (id, conversation_id, generation)
);

CREATE INDEX sampler_nested_execution_cell_idx ON sampler_nested_execution (conversation_id, generation, cell_id);

-- Every execution with the model's tool call it serves. A nested one belongs to the call that started its cell.
CREATE VIEW sampler_tool_execution AS
SELECT conversation_id, call_id, intent_id, generation, 'cell' AS effect_kind, cell_id FROM sampler_tool_dispatch
UNION ALL
SELECT n.conversation_id, d.call_id, n.intent_id, n.generation, i.effect_kind, n.cell_id
FROM sampler_nested_execution n
JOIN sampler_intent i ON i.id = n.intent_id
LEFT JOIN sampler_tool_dispatch d ON d.starts_cell AND d.conversation_id = n.conversation_id
    AND d.generation = n.generation AND d.cell_id = n.cell_id;

-- Tells central_sampler_activity listeners which Session's activity changed.
-- +goose StatementBegin
CREATE FUNCTION notify_sampler_activity() RETURNS trigger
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

CREATE TRIGGER sampler_activity_membership AFTER INSERT OR DELETE ON sampler_session
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_status AFTER UPDATE ON sampler_session
    FOR EACH ROW WHEN (
        ROW(OLD.id, OLD.conversation_id, OLD.service_spiffe_id, OLD.active_turn, OLD.active_command,
            OLD.setup_state, OLD.blocked, OLD.blocked_reason)
        IS DISTINCT FROM
        ROW(NEW.id, NEW.conversation_id, NEW.service_spiffe_id, NEW.active_turn, NEW.active_command,
            NEW.setup_state, NEW.blocked, NEW.blocked_reason))
    EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_queue AFTER INSERT OR DELETE OR UPDATE OF outcome, session_id, id ON sampler_command
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_pending AFTER UPDATE OF pending_intent_id, pending_intent_kind ON sampler_conversation
    FOR EACH ROW WHEN (OLD.pending_intent_id IS DISTINCT FROM NEW.pending_intent_id
        OR OLD.pending_intent_kind IS DISTINCT FROM NEW.pending_intent_kind)
    EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_intent AFTER INSERT OR DELETE OR UPDATE OF result_json, result_proto, effect_kind ON sampler_intent
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_cell AFTER INSERT OR DELETE OR UPDATE OF status ON sampler_cell
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_process AFTER INSERT OR DELETE ON sampler_process
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_process_status AFTER UPDATE OF status ON sampler_process
    FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION notify_sampler_activity();
