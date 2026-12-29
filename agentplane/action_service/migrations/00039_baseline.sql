-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM action_service_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('action_service_goose_version', 'action_service_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'action_service v39 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

CREATE TABLE public.action_decision (
    id uuid NOT NULL,
    request_id uuid NOT NULL,
    verdict text NOT NULL,
    provider text NOT NULL,
    decision_note text,
    idempotency_key text NOT NULL,
    decided_at timestamp with time zone NOT NULL,
    reason_code text,
    reason_description text,
    operator_issuer text,
    operator_subject text,
    policy_evidence_proto bytea,
    CONSTRAINT action_decision_operator_whole CHECK (((operator_issuer IS NULL) = (operator_subject IS NULL)))
);

CREATE TABLE public.action_event (
    request_id uuid NOT NULL,
    sequence bigint NOT NULL,
    state text NOT NULL,
    at timestamp with time zone NOT NULL,
    actor_proto bytea
);

CREATE TABLE public.action_execution (
    id uuid NOT NULL,
    request_id uuid NOT NULL,
    state text NOT NULL,
    created_at timestamp with time zone NOT NULL,
    started_at timestamp with time zone,
    completed_at timestamp with time zone,
    executor_id text,
    lease_token uuid,
    lease_expires_at timestamp with time zone,
    reconciled_at timestamp with time zone,
    result json,
    error bytea
);

CREATE TABLE public.action_executor_heartbeat (
    executor_id text NOT NULL,
    started_at timestamp with time zone NOT NULL,
    heartbeat_at timestamp with time zone NOT NULL
);

CREATE TABLE public.action_provider_progress (
    subscription_id uuid NOT NULL,
    request_id uuid NOT NULL,
    through_sequence bigint NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT action_provider_progress_through_sequence_check CHECK ((through_sequence >= 0))
);

CREATE TABLE public.action_push_delivery (
    request_id uuid NOT NULL,
    endpoint text NOT NULL,
    kind text NOT NULL
);

CREATE TABLE public.action_push_subscription (
    endpoint text NOT NULL,
    p256dh text NOT NULL,
    auth text NOT NULL,
    user_agent text,
    created_at timestamp with time zone NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL
);

CREATE TABLE public.action_request (
    id uuid NOT NULL,
    idempotency_key text NOT NULL,
    state text NOT NULL,
    version bigint NOT NULL,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    title text NOT NULL,
    description text,
    caller_namespace text,
    caller_name text,
    history_at timestamp with time zone,
    action_group text NOT NULL,
    action_name text NOT NULL,
    caller_uid text,
    caller_identity_name text,
    caller_identity_uid text,
    delegation_actor_proto bytea,
    provenance_session_id uuid,
    provenance_connection_id uuid,
    provenance_connection_grant_id uuid,
    execution_profile json,
    arguments json NOT NULL,
    presentation_contract text DEFAULT ''::text NOT NULL,
    presentation_binding_id text DEFAULT ''::text NOT NULL,
    rpc_method text DEFAULT ''::text NOT NULL,
    CONSTRAINT action_request_arguments_json_not_null CHECK ((arguments IS NOT NULL)),
    CONSTRAINT action_request_caller_uid_nonempty CHECK (((caller_uid IS NULL) OR (caller_uid <> ''::text))),
    CONSTRAINT action_request_delegation_attribution_whole CHECK ((((delegation_actor_proto IS NULL) AND (provenance_session_id IS NULL) AND (provenance_connection_id IS NULL) AND (provenance_connection_grant_id IS NULL)) OR ((delegation_actor_proto IS NOT NULL) AND (((provenance_session_id IS NOT NULL) AND (provenance_connection_id IS NULL) AND (provenance_connection_grant_id IS NULL)) OR ((provenance_session_id IS NULL) AND (provenance_connection_id IS NOT NULL) AND (provenance_connection_grant_id IS NOT NULL)))))),
    CONSTRAINT action_request_execution_profile_object CHECK (((execution_profile IS NULL) OR (json_typeof(execution_profile) = 'object'::text))),
    CONSTRAINT action_request_one_caller CHECK ((((caller_namespace IS NOT NULL) AND (caller_name IS NOT NULL) AND (caller_identity_name IS NULL) AND (caller_identity_uid IS NULL)) OR ((caller_namespace IS NULL) AND (caller_name IS NULL) AND (caller_uid IS NULL) AND (caller_identity_uid IS NOT NULL) AND (caller_identity_uid <> ''::text)))),
    CONSTRAINT presentation_binding_matches_contract CHECK (((presentation_contract = ''::text) = (presentation_binding_id = ''::text)))
);

COMMENT ON COLUMN public.action_request.caller_uid IS 'Verified ServiceAccount UID at admission; NULL means the admitting writer did not record it and is never backfilled.';

COMMENT ON COLUMN public.action_request.delegation_actor_proto IS 'Authenticated delegating actor at admission; NULL means the writer did not record it and is never reconstructed.';

COMMENT ON COLUMN public.action_request.provenance_session_id IS 'Typed Session audit correlation; NULL means no Session provenance was recorded.';

COMMENT ON COLUMN public.action_request.provenance_connection_id IS 'Typed Connection audit correlation; NULL means no Connection provenance was recorded.';

COMMENT ON COLUMN public.action_request.provenance_connection_grant_id IS 'Typed Connection grant audit correlation; NULL means no Connection provenance was recorded.';

COMMENT ON COLUMN public.action_request.execution_profile IS 'Non-secret snapshot of the authority context admitted for this request; NULL means the Action was unprofiled.';

CREATE TABLE public.action_service_background_migration (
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
    CONSTRAINT action_service_background_migration_pass_check CHECK ((pass > 0)),
    CONSTRAINT action_service_background_migration_pass_skipped_check CHECK ((pass_skipped >= 0)),
    CONSTRAINT action_service_background_migration_rows_done_check CHECK ((rows_done >= 0))
);

CREATE TABLE public.mcp_linkage_flow (
    id uuid NOT NULL,
    server_id text NOT NULL,
    state_hash text NOT NULL,
    verifier text NOT NULL,
    authorization_endpoint text NOT NULL,
    token_endpoint text NOT NULL,
    resource text,
    expires_at timestamp with time zone NOT NULL,
    consumed_at timestamp with time zone,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    scopes json NOT NULL,
    CONSTRAINT mcp_linkage_flow_scopes_json_not_null CHECK ((scopes IS NOT NULL))
);

CREATE TABLE public.mcp_oauth_token_state (
    id uuid NOT NULL,
    server_id text NOT NULL,
    access_token text NOT NULL,
    refresh_token text,
    token_type text NOT NULL,
    expires_at timestamp with time zone,
    token_revision integer NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    refresh_claim_id uuid,
    refresh_claim_expires_at timestamp with time zone,
    refresh_failure_count integer NOT NULL,
    refresh_failure_started_at timestamp with time zone,
    refresh_failure_latest_at timestamp with time zone,
    refresh_failure_action text,
    refresh_retry_at timestamp with time zone,
    refresh_failure_error text,
    scope json NOT NULL,
    CONSTRAINT mcp_oauth_token_state_refresh_failure_whole CHECK (((refresh_failure_action IS NULL) = (refresh_failure_error IS NULL))),
    CONSTRAINT mcp_oauth_token_state_scope_json_not_null CHECK ((scope IS NOT NULL))
);

CREATE TABLE public.mcp_server_linkage (
    server_id text NOT NULL,
    server_url text NOT NULL,
    revision integer NOT NULL,
    token_state_id uuid,
    token_endpoint text,
    resource text,
    linked_at timestamp with time zone,
    linked_by_issuer text,
    linked_by_subject text,
    scopes json NOT NULL,
    CONSTRAINT mcp_server_linkage_linked_by_whole CHECK (((linked_by_issuer IS NULL) = (linked_by_subject IS NULL))),
    CONSTRAINT mcp_server_linkage_scopes_json_not_null CHECK ((scopes IS NOT NULL))
);

ALTER TABLE ONLY public.action_decision
    ADD CONSTRAINT action_decision_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.action_decision
    ADD CONSTRAINT action_decision_provider_operator_idempotency_key UNIQUE NULLS NOT DISTINCT (provider, operator_issuer, operator_subject, idempotency_key);

ALTER TABLE ONLY public.action_decision
    ADD CONSTRAINT action_decision_request_id_key UNIQUE (request_id);

ALTER TABLE ONLY public.action_event
    ADD CONSTRAINT action_event_pkey PRIMARY KEY (request_id, sequence);

ALTER TABLE ONLY public.action_execution
    ADD CONSTRAINT action_execution_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.action_execution
    ADD CONSTRAINT action_execution_request_id_key UNIQUE (request_id);

ALTER TABLE ONLY public.action_executor_heartbeat
    ADD CONSTRAINT action_executor_heartbeat_pkey PRIMARY KEY (executor_id);

ALTER TABLE ONLY public.action_provider_progress
    ADD CONSTRAINT action_provider_progress_pkey PRIMARY KEY (subscription_id);

ALTER TABLE ONLY public.action_push_delivery
    ADD CONSTRAINT action_push_delivery_pkey PRIMARY KEY (request_id, endpoint);

ALTER TABLE ONLY public.action_push_subscription
    ADD CONSTRAINT action_push_subscription_pkey PRIMARY KEY (endpoint);

ALTER TABLE ONLY public.action_request
    ADD CONSTRAINT action_request_caller_idempotency_key UNIQUE (caller_namespace, caller_name, idempotency_key);

ALTER TABLE ONLY public.action_request
    ADD CONSTRAINT action_request_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.action_request
    ADD CONSTRAINT action_request_uid_idempotency_key UNIQUE (caller_identity_uid, idempotency_key);

ALTER TABLE ONLY public.action_service_background_migration
    ADD CONSTRAINT action_service_background_migration_pkey PRIMARY KEY (name);

ALTER TABLE ONLY public.mcp_linkage_flow
    ADD CONSTRAINT mcp_linkage_flow_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.mcp_linkage_flow
    ADD CONSTRAINT mcp_linkage_flow_state_hash_key UNIQUE (state_hash);

ALTER TABLE ONLY public.mcp_oauth_token_state
    ADD CONSTRAINT mcp_oauth_token_state_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.mcp_oauth_token_state
    ADD CONSTRAINT mcp_oauth_token_state_server_id_key UNIQUE (server_id);

ALTER TABLE ONLY public.mcp_server_linkage
    ADD CONSTRAINT mcp_server_linkage_pkey PRIMARY KEY (server_id);

CREATE INDEX action_provider_progress_expiry ON public.action_provider_progress USING btree (expires_at);

CREATE INDEX action_request_history_page ON public.action_request USING btree (history_at DESC, id DESC) WHERE (history_at IS NOT NULL);

CREATE INDEX action_request_pending_page ON public.action_request USING btree (created_at DESC, id DESC) WHERE (state = 'decision_pending'::text);

CREATE INDEX ix_action_execution_lease_sweep ON public.action_execution USING btree (lease_expires_at) WHERE (state = ANY (ARRAY['dispatching'::text, 'running'::text]));

CREATE INDEX ix_action_push_subscription_operator_subject ON public.action_push_subscription USING btree (operator_subject);

CREATE INDEX ix_action_request_caller_created ON public.action_request USING btree (caller_namespace, caller_name, created_at);

CREATE INDEX ix_action_request_state_created ON public.action_request USING btree (state, created_at);

ALTER TABLE ONLY public.action_decision
    ADD CONSTRAINT action_decision_request_id_fkey FOREIGN KEY (request_id) REFERENCES public.action_request(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.action_event
    ADD CONSTRAINT action_event_request_id_fkey FOREIGN KEY (request_id) REFERENCES public.action_request(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.action_execution
    ADD CONSTRAINT action_execution_request_id_fkey FOREIGN KEY (request_id) REFERENCES public.action_request(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.action_provider_progress
    ADD CONSTRAINT action_provider_progress_request_id_fkey FOREIGN KEY (request_id) REFERENCES public.action_request(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.action_push_delivery
    ADD CONSTRAINT action_push_delivery_endpoint_fkey FOREIGN KEY (endpoint) REFERENCES public.action_push_subscription(endpoint) ON DELETE CASCADE;

ALTER TABLE ONLY public.action_push_delivery
    ADD CONSTRAINT action_push_delivery_request_id_fkey FOREIGN KEY (request_id) REFERENCES public.action_request(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.mcp_server_linkage
    ADD CONSTRAINT mcp_server_linkage_token_state_id_fkey FOREIGN KEY (token_state_id) REFERENCES public.mcp_oauth_token_state(id) ON DELETE SET NULL;
