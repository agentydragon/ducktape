-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM runner_gateway_dispatcher_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('runner_gateway_dispatcher_goose_version', 'runner_gateway_dispatcher_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'runner_gateway_dispatcher v77 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

-- +goose StatementBegin
CREATE FUNCTION public.claim_dispatcher_session_id() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        IF TG_OP = 'UPDATE' AND OLD.session_id = NEW.session_id THEN
            RETURN NULL;
        END IF;
        IF TG_OP IN ('UPDATE', 'DELETE') THEN
            DELETE FROM dispatcher_session_id WHERE session_id = OLD.session_id;
        END IF;
        IF TG_OP IN ('UPDATE', 'INSERT') THEN
            INSERT INTO dispatcher_session_id VALUES (NEW.session_id);
        END IF;
        RETURN NULL;
    END;
    $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.dispatch_assign_version() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        NEW.version := nextval('dispatch_version_seq');
        RETURN NEW;
    END
    $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.initialize_session_placement() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO session_placement (session_id, environment_name, environment_uid)
    VALUES (NEW.session_id, NEW.environment_name, NEW.environment_uid);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.mailbox_event_digest(provider text, event_key text, payload bytea) RETURNS bytea
    LANGUAGE sql STABLE STRICT
    AS $$
    SELECT sha256(sha256(convert_to(provider, 'UTF8')) ||
                  sha256(convert_to(event_key, 'UTF8')) || sha256(payload))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.mailbox_insert_entry() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF (NEW.kind = 1) <> (NEW.payload IS NOT NULL) THEN
        RAISE EXCEPTION 'Mailbox content does not match its kind' USING ERRCODE = '23514';
    END IF;
    INSERT INTO mailbox_delivery (session_id, cursor, kind, created_at, content_id, provider,
        source_event_key, subscription_ids, message_id, sender_identity_name, sender_identity_uid,
        sender_environment_name, idempotency_key, from_session, sender_environment_uid)
    VALUES (NEW.session_id, NEW.cursor, NEW.kind, NEW.created_at, mailbox_store_content(NEW),
        NEW.provider, NEW.source_event_key, NEW.subscription_ids, NEW.message_id,
        NEW.sender_identity_name, NEW.sender_identity_uid, NEW.sender_environment_name,
        NEW.idempotency_key, NEW.from_session, NEW.sender_environment_uid);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.mailbox_release_content() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM c.content_id FROM mailbox_content c
    WHERE c.content_id IN (SELECT content_id FROM removed)
    ORDER BY c.content_id FOR UPDATE;
    DELETE FROM mailbox_content c WHERE c.content_id IN (SELECT content_id FROM removed)
        AND NOT EXISTS (SELECT FROM mailbox_delivery d WHERE d.content_id = c.content_id);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TABLE public.mailbox_content (
    content_id uuid DEFAULT gen_random_uuid() NOT NULL,
    payload bytea,
    body text,
    event_digest bytea,
    CONSTRAINT mailbox_content_check CHECK ((num_nonnulls(payload, body) = 1)),
    CONSTRAINT mailbox_content_check1 CHECK (((event_digest IS NULL) = (payload IS NULL)))
);

CREATE TABLE public.mailbox_delivery (
    session_id character varying NOT NULL,
    cursor bigint NOT NULL,
    kind integer NOT NULL,
    created_at timestamp with time zone NOT NULL,
    content_id uuid NOT NULL,
    provider character varying,
    source_event_key character varying,
    subscription_ids text[],
    message_id uuid,
    sender_identity_name character varying,
    sender_identity_uid character varying,
    sender_environment_name character varying,
    idempotency_key character varying,
    from_session character varying,
    sender_environment_uid text,
    CONSTRAINT mailbox_delivery_check CHECK (((sender_environment_uid IS NULL) OR ((kind = 2) AND (sender_environment_uid <> ''::text)))),
    CONSTRAINT mailbox_delivery_check1 CHECK ((((kind = 1) AND (provider IS NOT NULL) AND (source_event_key IS NOT NULL) AND (subscription_ids IS NOT NULL) AND (message_id IS NULL) AND (sender_identity_name IS NULL) AND (sender_identity_uid IS NULL) AND (sender_environment_name IS NULL) AND (idempotency_key IS NULL) AND (from_session IS NULL)) OR ((kind = 2) AND (provider IS NULL) AND (source_event_key IS NULL) AND (subscription_ids IS NULL) AND (message_id IS NOT NULL) AND (sender_identity_name IS NOT NULL) AND (sender_identity_uid IS NOT NULL) AND (sender_environment_name IS NOT NULL) AND (idempotency_key IS NOT NULL)))),
    CONSTRAINT mailbox_delivery_cursor_check CHECK ((cursor > 0))
);

CREATE VIEW public.mailbox_item AS
 SELECT d.session_id,
    d.cursor,
    d.kind,
    d.created_at,
    d.provider,
    d.source_event_key,
    d.subscription_ids,
    c.payload,
    d.message_id,
    d.sender_identity_name,
    d.sender_identity_uid,
    d.sender_environment_name,
    d.idempotency_key,
    c.body,
    d.from_session,
    d.sender_environment_uid
   FROM (public.mailbox_delivery d
     JOIN public.mailbox_content c USING (content_id));

-- +goose StatementBegin
CREATE FUNCTION public.mailbox_store_content(e public.mailbox_item) RETURNS uuid
    LANGUAGE plpgsql
    AS $$
DECLARE
    stored_id uuid;
    same_payload boolean;
    fingerprint bytea := mailbox_event_digest(e.provider, e.source_event_key, e.payload);
BEGIN
    IF e.kind = 2 THEN
        INSERT INTO mailbox_content (body) VALUES (e.body) RETURNING content_id INTO stored_id;
        RETURN stored_id;
    END IF;
    IF e.body IS NOT NULL THEN
        RAISE EXCEPTION 'Event cannot contain a message body' USING ERRCODE = '23514';
    END IF;
    LOOP
        -- Hold the reference until the delivery FK is in place. A competing
        -- insert or last-reference deletion can win between statements.
        SELECT content_id, payload = e.payload INTO stored_id, same_payload
        FROM mailbox_content WHERE event_digest = fingerprint FOR KEY SHARE;
        IF FOUND THEN
            IF NOT same_payload THEN
                RAISE EXCEPTION 'Mailbox event digest collision';
            END IF;
            RETURN stored_id;
        END IF;
        INSERT INTO mailbox_content (event_digest, payload) VALUES (fingerprint, e.payload)
        ON CONFLICT (event_digest) WHERE event_digest IS NOT NULL DO NOTHING
        RETURNING content_id INTO stored_id;
        IF FOUND THEN
            RETURN stored_id;
        END IF;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.mailbox_subscription_changed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        NEW.revision := nextval('mailbox_subscription_revision');
    END IF;
    PERFORM pg_notify('agentplane_dispatcher_mailbox', NEW.session_id);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.version_historical_session_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        UPDATE historical_session_watch_version SET version = version + 1
            WHERE singleton RETURNING version INTO NEW.version;
        PERFORM pg_notify('agentplane_dispatcher_session', 'historical_threads');
        RETURN NEW;
    END;
    $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.version_session_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        -- The counter's row lock lasts until commit. A sequence alone lets a later
        -- version commit first and advance a reader past an uncommitted change.
        UPDATE session_watch_version SET version = version + 1
            WHERE singleton RETURNING version INTO NEW.version;
        PERFORM pg_notify('agentplane_dispatcher_session', 'all');
        PERFORM pg_notify('agentplane_dispatcher_session',
            'identity:' || NEW.execution_identity_name || ':' || NEW.execution_identity_uid::text);
        RETURN NEW;
    END;
    $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.wake_subscription_provider() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM pg_notify('agentplane_dispatcher_provider', COALESCE(NEW.provider, OLD.provider));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TABLE public.deleted_environment (
    environment_uid uuid CONSTRAINT deleted_sandbox_sandbox_uid_not_null NOT NULL
);

CREATE TABLE public.dispatch_record (
    "position" bigint CONSTRAINT dispatch_position_not_null NOT NULL,
    command_id character varying CONSTRAINT dispatch_command_id_not_null NOT NULL,
    session_id character varying CONSTRAINT dispatch_session_id_not_null NOT NULL,
    environment_name character varying CONSTRAINT dispatch_sandbox_name_not_null NOT NULL,
    environment_uid uuid CONSTRAINT dispatch_sandbox_uid_not_null NOT NULL,
    command bytea CONSTRAINT dispatch_command_not_null NOT NULL,
    reason character varying,
    admission bytea,
    created_at timestamp with time zone CONSTRAINT dispatch_created_at_not_null NOT NULL,
    updated_at timestamp with time zone CONSTRAINT dispatch_updated_at_not_null NOT NULL,
    wake_from_incarnation character varying,
    wake_requested_at timestamp with time zone,
    traceparent character varying DEFAULT ''::character varying CONSTRAINT dispatch_traceparent_not_null NOT NULL,
    delivery_blocker bytea,
    wake_assessment bytea DEFAULT decode('0801'::text, 'hex'::text) CONSTRAINT dispatch_wake_assessment_not_null NOT NULL,
    delivery_attempted boolean DEFAULT false CONSTRAINT dispatch_delivery_attempted_not_null NOT NULL,
    actor_identity_name character varying,
    actor_identity_uid character varying,
    actor_identity_pod_name character varying,
    actor_identity_pod_uid character varying,
    version bigint CONSTRAINT dispatch_version_not_null NOT NULL,
    operation_value integer CONSTRAINT dispatch_operation_value_not_null NOT NULL,
    state_value integer CONSTRAINT dispatch_state_value_not_null NOT NULL,
    service_spiffe_id text,
    delegated_identity_name text,
    delegated_identity_uid uuid,
    action_request_id uuid,
    action_execution_id uuid,
    receipt_name character varying,
    receipt_uid uuid,
    CONSTRAINT ck_dispatch_actor_identity CHECK ((((actor_identity_name IS NULL) = (actor_identity_uid IS NULL)) AND ((actor_identity_pod_name IS NULL) = (actor_identity_pod_uid IS NULL)) AND ((actor_identity_pod_name IS NULL) OR (actor_identity_name IS NOT NULL)))),
    CONSTRAINT ck_dispatch_service_proof CHECK ((((service_spiffe_id IS NULL) OR ((service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$'::text) AND (actor_identity_name IS NULL))) AND ((num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 0) OR ((service_spiffe_id IS NOT NULL) AND (delegated_identity_name <> ''::text) AND (num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 4))))),
    CONSTRAINT receipt_address_pair CHECK (((receipt_name IS NULL) = (receipt_uid IS NULL)))
);

ALTER TABLE public.dispatch_record ALTER COLUMN "position" ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.dispatch_position_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE SEQUENCE public.dispatch_version_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE public.dispatch_watch_retention (
    singleton boolean DEFAULT true NOT NULL,
    pruned_through bigint DEFAULT 0 NOT NULL,
    CONSTRAINT dispatch_watch_retention_pruned_through_check CHECK ((pruned_through >= 0)),
    CONSTRAINT dispatch_watch_retention_singleton_check CHECK (singleton)
);

CREATE TABLE public.dispatcher_background_migration (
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
    CONSTRAINT dispatcher_background_migration_pass_check CHECK ((pass > 0)),
    CONSTRAINT dispatcher_background_migration_pass_skipped_check CHECK ((pass_skipped >= 0)),
    CONSTRAINT dispatcher_background_migration_rows_done_check CHECK ((rows_done >= 0))
);

CREATE TABLE public.dispatcher_session_id (
    session_id text CONSTRAINT dispatcher_thread_id_session_id_not_null NOT NULL
);

CREATE TABLE public.historical_session (
    session_id text CONSTRAINT historical_thread_session_id_not_null NOT NULL,
    archived boolean CONSTRAINT historical_thread_archived_not_null NOT NULL,
    version bigint CONSTRAINT historical_thread_version_not_null NOT NULL,
    CONSTRAINT historical_thread_session_id_check CHECK ((session_id = ((session_id)::uuid)::text))
);

CREATE TABLE public.historical_session_watch_version (
    singleton boolean DEFAULT true CONSTRAINT historical_thread_watch_version_singleton_not_null NOT NULL,
    version bigint CONSTRAINT historical_thread_watch_version_version_not_null NOT NULL,
    CONSTRAINT historical_thread_watch_version_singleton_check CHECK (singleton),
    CONSTRAINT historical_thread_watch_version_version_check CHECK ((version >= 0))
);

CREATE TABLE public.identity_wake_reservation (
    caller_namespace character varying DEFAULT ''::character varying CONSTRAINT wake_attempt_caller_namespace_not_null NOT NULL,
    caller_name character varying DEFAULT ''::character varying CONSTRAINT wake_attempt_caller_name_not_null NOT NULL,
    environment_uid uuid CONSTRAINT wake_attempt_sandbox_uid_not_null NOT NULL,
    wake_generation bigint CONSTRAINT wake_attempt_wake_generation_not_null NOT NULL,
    attempted_at timestamp with time zone CONSTRAINT wake_attempt_attempted_at_not_null NOT NULL,
    caller_uid character varying CONSTRAINT wake_attempt_caller_uid_not_null NOT NULL,
    CONSTRAINT identity_wake_reservation_caller_uid_required CHECK (((caller_uid)::text <> ''::text))
);

CREATE TABLE public.mailbox_subscription (
    subscription_id uuid DEFAULT gen_random_uuid() NOT NULL,
    session_id character varying NOT NULL,
    provider text NOT NULL,
    provider_spiffe_id text NOT NULL,
    source_spec bytea NOT NULL,
    created_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    cancelled_at timestamp with time zone,
    accepted boolean,
    decision_cursor bigint,
    creation_key text,
    lifetime_days integer,
    revision bigint NOT NULL,
    CONSTRAINT mailbox_subscription_check CHECK ((expires_at > created_at)),
    CONSTRAINT mailbox_subscription_check1 CHECK (((accepted IS NULL) = (decision_cursor IS NULL))),
    CONSTRAINT mailbox_subscription_check2 CHECK (((creation_key IS NULL) = (lifetime_days IS NULL))),
    CONSTRAINT mailbox_subscription_creation_key_check CHECK (((length(creation_key) >= 1) AND (length(creation_key) <= 200))),
    CONSTRAINT mailbox_subscription_lifetime_days_check CHECK (((lifetime_days >= 1) AND (lifetime_days <= 30))),
    CONSTRAINT mailbox_subscription_provider_check CHECK ((provider <> ''::text)),
    CONSTRAINT mailbox_subscription_provider_spiffe_id_check CHECK ((provider_spiffe_id <> ''::text)),
    CONSTRAINT mailbox_subscription_source_spec_check CHECK ((octet_length(source_spec) > 0))
);

CREATE SEQUENCE public.mailbox_subscription_revision
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.mailbox_subscription_revision OWNED BY public.mailbox_subscription.revision;

CREATE TABLE public.service_wake_reservation (
    service_spiffe_id character varying CONSTRAINT service_wake_attempt_service_spiffe_id_not_null NOT NULL,
    environment_uid uuid CONSTRAINT service_wake_attempt_sandbox_uid_not_null NOT NULL,
    wake_generation bigint CONSTRAINT service_wake_attempt_wake_generation_not_null NOT NULL,
    attempted_at timestamp with time zone CONSTRAINT service_wake_attempt_attempted_at_not_null NOT NULL
);

CREATE TABLE public.session_activity_watch (
    environment_uid uuid,
    holder uuid,
    expires_at timestamp with time zone,
    stream_epoch uuid,
    central_sampler boolean,
    CONSTRAINT activity_host_key CHECK ((((environment_uid IS NOT NULL) AND (central_sampler IS NULL)) OR ((environment_uid IS NULL) AND (central_sampler IS TRUE))))
);

CREATE TABLE public.session_delivery_lease (
    session_id character varying NOT NULL,
    holder uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL
);

CREATE TABLE public.session_handoff (
    session_id character varying NOT NULL,
    generation bigint NOT NULL,
    previous_uid uuid NOT NULL,
    destination_name character varying NOT NULL,
    destination_uid uuid NOT NULL,
    seal bytea,
    history_transferred boolean DEFAULT false NOT NULL,
    completed_at timestamp with time zone,
    CONSTRAINT session_handoff_check CHECK ((destination_uid <> previous_uid)),
    CONSTRAINT session_handoff_generation_check CHECK ((generation > 0))
);

CREATE TABLE public.session_mailbox (
    session_id character varying NOT NULL,
    mailbox_id uuid DEFAULT gen_random_uuid() NOT NULL,
    last_cursor bigint DEFAULT 0 NOT NULL,
    acknowledged bigint DEFAULT 0 NOT NULL,
    covered bigint DEFAULT 0 NOT NULL,
    notice_command_id character varying,
    notice_through bigint,
    CONSTRAINT session_mailbox_acknowledged_check CHECK ((acknowledged >= 0)),
    CONSTRAINT session_mailbox_acknowledged_within_cursor CHECK ((acknowledged <= last_cursor)),
    CONSTRAINT session_mailbox_covered_check CHECK ((covered >= 0)),
    CONSTRAINT session_mailbox_covered_within_cursor CHECK ((covered <= last_cursor)),
    CONSTRAINT session_mailbox_last_cursor_check CHECK ((last_cursor >= 0)),
    CONSTRAINT session_mailbox_notice_shape CHECK ((((notice_command_id IS NULL) = (notice_through IS NULL)) AND ((notice_through IS NULL) OR (notice_through <= covered))))
);

CREATE TABLE public.session_placement (
    session_id character varying NOT NULL,
    generation bigint DEFAULT 1 NOT NULL,
    environment_name character varying,
    environment_uid uuid,
    CONSTRAINT session_placement_check CHECK (((environment_name IS NULL) = (environment_uid IS NULL))),
    CONSTRAINT session_placement_generation_check CHECK ((generation > 0))
);

CREATE TABLE public.session_record (
    session_id character varying CONSTRAINT session_session_id_not_null NOT NULL,
    environment_name character varying CONSTRAINT session_sandbox_name_not_null NOT NULL,
    environment_uid uuid CONSTRAINT session_sandbox_uid_not_null NOT NULL,
    spec bytea CONSTRAINT session_spec_not_null NOT NULL,
    setup_script character varying,
    reason character varying,
    created_at timestamp with time zone CONSTRAINT session_created_at_not_null NOT NULL,
    updated_at timestamp with time zone CONSTRAINT session_updated_at_not_null NOT NULL,
    wake_from_incarnation character varying,
    wake_requested_at timestamp with time zone,
    traceparent character varying DEFAULT ''::character varying CONSTRAINT session_traceparent_not_null NOT NULL,
    delivery_blocker bytea,
    wake_assessment bytea DEFAULT decode('0801'::text, 'hex'::text) CONSTRAINT session_wake_assessment_not_null NOT NULL,
    environment_deleted_at timestamp with time zone,
    execution_identity_name character varying,
    execution_identity_uid uuid,
    creator_identity_name character varying,
    creator_identity_uid character varying,
    creator_identity_pod_name character varying,
    creator_identity_pod_uid character varying,
    version bigint DEFAULT 0 CONSTRAINT session_version_not_null NOT NULL,
    activity bytea,
    activity_epoch uuid,
    state_value integer CONSTRAINT session_state_value_not_null NOT NULL,
    closed_at timestamp with time zone,
    archived_at timestamp with time zone,
    service_spiffe_id text,
    delegated_identity_name text,
    delegated_identity_uid uuid,
    action_request_id uuid,
    action_execution_id uuid,
    native_continuation bytea,
    retain_detached_input boolean DEFAULT false CONSTRAINT session_retain_detached_input_not_null NOT NULL,
    creation_spec bytea,
    harness_store_uid uuid,
    CONSTRAINT ck_session_creator_identity CHECK ((((creator_identity_name IS NULL) = (creator_identity_uid IS NULL)) AND ((creator_identity_pod_name IS NULL) = (creator_identity_pod_uid IS NULL)) AND ((creator_identity_pod_name IS NULL) OR (creator_identity_name IS NOT NULL)))),
    CONSTRAINT ck_session_execution_identity CHECK (((execution_identity_name IS NULL) = (execution_identity_uid IS NULL))),
    CONSTRAINT ck_session_service_proof CHECK ((((service_spiffe_id IS NULL) OR ((service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$'::text) AND (creator_identity_name IS NULL))) AND ((num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 0) OR ((service_spiffe_id IS NOT NULL) AND (delegated_identity_name <> ''::text) AND (num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 4))))),
    CONSTRAINT retained_input_requires_deletion CHECK (((NOT retain_detached_input) OR (environment_deleted_at IS NOT NULL))),
    CONSTRAINT session_archive_requires_closed CHECK (((archived_at IS NULL) OR (closed_at IS NOT NULL))),
    CONSTRAINT session_continuation_is_indexed CHECK ((((native_continuation IS NULL) = (harness_store_uid IS NULL)) AND (harness_store_uid IS DISTINCT FROM '00000000-0000-0000-0000-000000000000'::uuid))),
    CONSTRAINT session_materialization_state CHECK ((state_value = ANY (ARRAY[1, 2, 3, 4, 5])))
);

CREATE TABLE public.session_subscription (
    subscription_id uuid NOT NULL,
    watched_session_id character varying NOT NULL,
    observed_version bigint DEFAULT 0 NOT NULL,
    observed_status bytea
);

CREATE TABLE public.session_watch_version (
    singleton boolean DEFAULT true NOT NULL,
    version bigint NOT NULL,
    CONSTRAINT session_watch_version_singleton_check CHECK (singleton),
    CONSTRAINT session_watch_version_version_check CHECK ((version >= 0))
);

CREATE TABLE public.subscription_provider_status (
    subscription_id uuid NOT NULL,
    provider_spiffe_id text NOT NULL,
    diagnostics bytea NOT NULL
);

ALTER TABLE ONLY public.mailbox_item ALTER COLUMN created_at SET DEFAULT now();

ALTER TABLE ONLY public.mailbox_subscription ALTER COLUMN revision SET DEFAULT nextval('public.mailbox_subscription_revision'::regclass);

INSERT INTO public.dispatch_watch_retention (singleton, pruned_through) VALUES (true, 0);

INSERT INTO public.historical_session_watch_version (singleton, version) VALUES (true, 0);

INSERT INTO public.session_watch_version (singleton, version) VALUES (true, 0);

ALTER TABLE ONLY public.deleted_environment
    ADD CONSTRAINT deleted_environment_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.dispatch_record
    ADD CONSTRAINT dispatch_command_id_key UNIQUE (command_id);

ALTER TABLE ONLY public.dispatch_record
    ADD CONSTRAINT dispatch_pkey PRIMARY KEY ("position");

ALTER TABLE ONLY public.dispatch_watch_retention
    ADD CONSTRAINT dispatch_watch_retention_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.dispatcher_background_migration
    ADD CONSTRAINT dispatcher_background_migration_pkey PRIMARY KEY (name);

ALTER TABLE ONLY public.dispatcher_session_id
    ADD CONSTRAINT dispatcher_thread_id_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.historical_session
    ADD CONSTRAINT historical_thread_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.historical_session_watch_version
    ADD CONSTRAINT historical_thread_watch_version_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.identity_wake_reservation
    ADD CONSTRAINT identity_wake_reservation_pkey PRIMARY KEY (caller_namespace, caller_name, caller_uid, environment_uid, wake_generation);

ALTER TABLE ONLY public.mailbox_content
    ADD CONSTRAINT mailbox_content_pkey PRIMARY KEY (content_id);

ALTER TABLE ONLY public.mailbox_delivery
    ADD CONSTRAINT mailbox_delivery_pkey PRIMARY KEY (session_id, cursor);

ALTER TABLE ONLY public.mailbox_subscription
    ADD CONSTRAINT mailbox_subscription_pkey PRIMARY KEY (subscription_id);

ALTER TABLE ONLY public.mailbox_subscription
    ADD CONSTRAINT mailbox_subscription_session_id_creation_key_key UNIQUE (session_id, creation_key);

ALTER TABLE ONLY public.mailbox_subscription
    ADD CONSTRAINT mailbox_subscription_session_id_revision_key UNIQUE (session_id, revision);

ALTER TABLE ONLY public.service_wake_reservation
    ADD CONSTRAINT service_wake_reservation_pkey PRIMARY KEY (service_spiffe_id, environment_uid, wake_generation);

ALTER TABLE ONLY public.session_activity_watch
    ADD CONSTRAINT session_activity_watch_central_sampler_key UNIQUE (central_sampler);

ALTER TABLE ONLY public.session_activity_watch
    ADD CONSTRAINT session_activity_watch_environment_uid_key UNIQUE (environment_uid);

ALTER TABLE ONLY public.session_delivery_lease
    ADD CONSTRAINT session_delivery_lease_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_handoff
    ADD CONSTRAINT session_handoff_pkey PRIMARY KEY (session_id, generation);

ALTER TABLE ONLY public.session_mailbox
    ADD CONSTRAINT session_mailbox_mailbox_id_key UNIQUE (mailbox_id);

ALTER TABLE ONLY public.session_mailbox
    ADD CONSTRAINT session_mailbox_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_record
    ADD CONSTRAINT session_opening_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_placement
    ADD CONSTRAINT session_placement_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.session_subscription
    ADD CONSTRAINT session_subscription_pkey PRIMARY KEY (subscription_id);

ALTER TABLE ONLY public.session_watch_version
    ADD CONSTRAINT session_watch_version_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.subscription_provider_status
    ADD CONSTRAINT subscription_provider_status_pkey PRIMARY KEY (subscription_id);

CREATE UNIQUE INDEX historical_thread_version_idx ON public.historical_session USING btree (version);

CREATE INDEX ix_dispatch_active_session_position_value ON public.dispatch_record USING btree (session_id, "position") WHERE (state_value = ANY (ARRAY[1, 2]));

CREATE INDEX ix_dispatch_environment_name ON public.dispatch_record USING btree (environment_name);

CREATE INDEX ix_dispatch_environment_uid_state_value ON public.dispatch_record USING btree (environment_uid, state_value);

CREATE INDEX ix_dispatch_recent_session_state_value_version ON public.dispatch_record USING btree (session_id, state_value, version DESC) WHERE (state_value = ANY (ARRAY[3, 6, 7, 8]));

CREATE INDEX ix_dispatch_session_position ON public.dispatch_record USING btree (session_id, "position");

CREATE INDEX ix_dispatch_session_state_value ON public.dispatch_record USING btree (session_id, state_value);

CREATE UNIQUE INDEX ix_dispatch_version ON public.dispatch_record USING btree (version);

CREATE INDEX ix_identity_wake_reservation_caller_time ON public.identity_wake_reservation USING btree (caller_namespace, caller_name, caller_uid, attempted_at);

CREATE INDEX ix_service_wake_reservation_time ON public.service_wake_reservation USING btree (attempted_at);

CREATE INDEX ix_session_environment_uid ON public.session_record USING btree (environment_uid);

CREATE UNIQUE INDEX mailbox_content_event ON public.mailbox_content USING btree (event_digest) WHERE (event_digest IS NOT NULL);

CREATE INDEX mailbox_delivery_content ON public.mailbox_delivery USING btree (content_id);

CREATE UNIQUE INDEX mailbox_delivery_event_key ON public.mailbox_delivery USING btree (session_id, provider, source_event_key) WHERE (kind = 1);

CREATE UNIQUE INDEX mailbox_delivery_message_id ON public.mailbox_delivery USING btree (message_id) WHERE (kind = 2);

CREATE UNIQUE INDEX mailbox_delivery_message_key ON public.mailbox_delivery USING btree (session_id, sender_identity_name, sender_identity_uid, idempotency_key) WHERE (kind = 2);

CREATE INDEX mailbox_subscription_session ON public.mailbox_subscription USING btree (session_id);

CREATE UNIQUE INDEX session_activity_stream_epoch ON public.session_activity_watch USING btree (stream_epoch);

CREATE INDEX session_harness_store ON public.session_record USING btree (harness_store_uid, session_id) WHERE (harness_store_uid IS NOT NULL);

CREATE INDEX session_subscription_target ON public.session_subscription USING btree (watched_session_id);

CREATE INDEX session_version_idx ON public.session_record USING btree (version);

CREATE RULE mailbox_merge_subscriptions AS
    ON UPDATE TO public.mailbox_item DO INSTEAD  UPDATE public.mailbox_delivery SET subscription_ids = new.subscription_ids
  WHERE (((mailbox_delivery.session_id)::text = (old.session_id)::text) AND (mailbox_delivery.cursor = old.cursor));

CREATE TRIGGER claim_historical_thread_id AFTER INSERT OR DELETE OR UPDATE OF session_id ON public.historical_session FOR EACH ROW EXECUTE FUNCTION public.claim_dispatcher_session_id();

CREATE TRIGGER claim_session_id AFTER INSERT OR DELETE OR UPDATE OF session_id ON public.session_record FOR EACH ROW EXECUTE FUNCTION public.claim_dispatcher_session_id();

CREATE TRIGGER dispatch_assign_version BEFORE INSERT OR UPDATE ON public.dispatch_record FOR EACH ROW EXECUTE FUNCTION public.dispatch_assign_version();

CREATE TRIGGER historical_thread_version BEFORE INSERT OR UPDATE ON public.historical_session FOR EACH ROW EXECUTE FUNCTION public.version_historical_session_write();

CREATE TRIGGER initialize_session_placement AFTER INSERT ON public.session_record FOR EACH ROW EXECUTE FUNCTION public.initialize_session_placement();

CREATE TRIGGER mailbox_insert INSTEAD OF INSERT ON public.mailbox_item FOR EACH ROW EXECUTE FUNCTION public.mailbox_insert_entry();

CREATE TRIGGER mailbox_release AFTER DELETE ON public.mailbox_delivery REFERENCING OLD TABLE AS removed FOR EACH STATEMENT EXECUTE FUNCTION public.mailbox_release_content();

CREATE TRIGGER mailbox_subscription_changed BEFORE INSERT OR UPDATE ON public.mailbox_subscription FOR EACH ROW EXECUTE FUNCTION public.mailbox_subscription_changed();

CREATE TRIGGER session_watch_write BEFORE INSERT OR UPDATE ON public.session_record FOR EACH ROW EXECUTE FUNCTION public.version_session_write();

CREATE TRIGGER wake_subscription_provider AFTER INSERT OR DELETE OR UPDATE OF accepted, cancelled_at, expires_at, provider_spiffe_id ON public.mailbox_subscription FOR EACH ROW EXECUTE FUNCTION public.wake_subscription_provider();

ALTER TABLE ONLY public.mailbox_delivery
    ADD CONSTRAINT mailbox_delivery_content_id_fkey FOREIGN KEY (content_id) REFERENCES public.mailbox_content(content_id);

ALTER TABLE ONLY public.mailbox_delivery
    ADD CONSTRAINT mailbox_delivery_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_mailbox(session_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.mailbox_subscription
    ADD CONSTRAINT mailbox_subscription_session_id_decision_cursor_fkey FOREIGN KEY (session_id, decision_cursor) REFERENCES public.mailbox_delivery(session_id, cursor);

ALTER TABLE ONLY public.mailbox_subscription
    ADD CONSTRAINT mailbox_subscription_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_mailbox(session_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.session_handoff
    ADD CONSTRAINT session_handoff_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_record(session_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.session_mailbox
    ADD CONSTRAINT session_mailbox_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_record(session_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.session_placement
    ADD CONSTRAINT session_placement_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.session_record(session_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.session_subscription
    ADD CONSTRAINT session_subscription_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES public.mailbox_subscription(subscription_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.session_subscription
    ADD CONSTRAINT session_subscription_watched_session_id_fkey FOREIGN KEY (watched_session_id) REFERENCES public.session_record(session_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.subscription_provider_status
    ADD CONSTRAINT subscription_provider_status_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES public.mailbox_subscription(subscription_id) ON DELETE CASCADE;
