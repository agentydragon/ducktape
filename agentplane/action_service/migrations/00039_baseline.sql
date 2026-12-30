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

-- Action requests

CREATE TABLE action_request (
    id uuid PRIMARY KEY,
    idempotency_key text NOT NULL,
    state text NOT NULL,
    version bigint NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    title text NOT NULL,
    description text,
    caller_namespace text,
    caller_name text,
    history_at timestamptz,
    action_group text NOT NULL,
    action_name text NOT NULL,
    caller_uid text CONSTRAINT action_request_caller_uid_nonempty CHECK (caller_uid IS NULL OR caller_uid <> ''),
    caller_identity_name text,
    caller_identity_uid text,
    delegation_actor_proto bytea,
    provenance_session_id uuid,
    provenance_connection_id uuid,
    provenance_connection_grant_id uuid,
    execution_profile json CONSTRAINT action_request_execution_profile_object CHECK (
        execution_profile IS NULL OR json_typeof(execution_profile) = 'object'
    ),
    arguments json NOT NULL CONSTRAINT action_request_arguments_json_not_null CHECK (arguments IS NOT NULL),
    presentation_contract text DEFAULT '' NOT NULL,
    presentation_binding_id text DEFAULT '' NOT NULL,
    rpc_method text DEFAULT '' NOT NULL,
    CONSTRAINT action_request_caller_idempotency_key UNIQUE (caller_namespace, caller_name, idempotency_key),
    CONSTRAINT action_request_uid_idempotency_key UNIQUE (caller_identity_uid, idempotency_key),
    -- The caller is either a ServiceAccount or an Identity.
    CONSTRAINT action_request_one_caller CHECK (
        (
            caller_namespace IS NOT NULL AND caller_name IS NOT NULL
            AND caller_identity_name IS NULL AND caller_identity_uid IS NULL
        ) OR (
            caller_namespace IS NULL AND caller_name IS NULL AND caller_uid IS NULL
            AND caller_identity_uid IS NOT NULL AND caller_identity_uid <> ''
        )
    ),
    -- A delegated request records its actor and exactly one origin: a Session, or a Connection with its grant.
    CONSTRAINT action_request_delegation_attribution_whole CHECK (
        (
            delegation_actor_proto IS NULL AND provenance_session_id IS NULL
            AND provenance_connection_id IS NULL AND provenance_connection_grant_id IS NULL
        ) OR (
            delegation_actor_proto IS NOT NULL AND (
                (
                    provenance_session_id IS NOT NULL
                    AND provenance_connection_id IS NULL AND provenance_connection_grant_id IS NULL
                ) OR (
                    provenance_session_id IS NULL
                    AND provenance_connection_id IS NOT NULL AND provenance_connection_grant_id IS NOT NULL
                )
            )
        )
    ),
    CONSTRAINT presentation_binding_matches_contract CHECK (
        (presentation_contract = '') = (presentation_binding_id = '')
    )
);

COMMENT ON COLUMN action_request.caller_uid IS 'Verified ServiceAccount UID at admission; NULL means the admitting writer did not record it and is never backfilled.';
COMMENT ON COLUMN action_request.delegation_actor_proto IS 'Authenticated delegating actor at admission; NULL means the writer did not record it and is never reconstructed.';
COMMENT ON COLUMN action_request.provenance_session_id IS 'Typed Session audit correlation; NULL means no Session provenance was recorded.';
COMMENT ON COLUMN action_request.provenance_connection_id IS 'Typed Connection audit correlation; NULL means no Connection provenance was recorded.';
COMMENT ON COLUMN action_request.provenance_connection_grant_id IS 'Typed Connection grant audit correlation; NULL means no Connection provenance was recorded.';
COMMENT ON COLUMN action_request.execution_profile IS 'Non-secret snapshot of the authority context admitted for this request; NULL means the Action was unprofiled.';

CREATE INDEX ix_action_request_caller_created ON action_request (caller_namespace, caller_name, created_at);
CREATE INDEX ix_action_request_state_created ON action_request (state, created_at);
CREATE INDEX action_request_pending_page ON action_request (created_at DESC, id DESC) WHERE state = 'decision_pending';
CREATE INDEX action_request_history_page ON action_request (history_at DESC, id DESC) WHERE history_at IS NOT NULL;

CREATE TABLE action_event (
    request_id uuid REFERENCES action_request ON DELETE CASCADE,
    sequence bigint,
    state text NOT NULL,
    at timestamptz NOT NULL,
    actor_proto bytea,
    PRIMARY KEY (request_id, sequence)
);

CREATE TABLE action_decision (
    id uuid PRIMARY KEY,
    request_id uuid NOT NULL UNIQUE REFERENCES action_request ON DELETE CASCADE,
    verdict text NOT NULL,
    provider text NOT NULL,
    decision_note text,
    idempotency_key text NOT NULL,
    decided_at timestamptz NOT NULL,
    reason_code text,
    reason_description text,
    operator_issuer text,
    operator_subject text,
    policy_evidence_proto bytea,
    CONSTRAINT action_decision_provider_operator_idempotency_key
        UNIQUE NULLS NOT DISTINCT (provider, operator_issuer, operator_subject, idempotency_key),
    CONSTRAINT action_decision_operator_whole CHECK ((operator_issuer IS NULL) = (operator_subject IS NULL))
);

-- Execution

CREATE TABLE action_execution (
    id uuid PRIMARY KEY,
    request_id uuid NOT NULL UNIQUE REFERENCES action_request ON DELETE CASCADE,
    state text NOT NULL,
    created_at timestamptz NOT NULL,
    started_at timestamptz,
    completed_at timestamptz,
    executor_id text,
    lease_token uuid,
    lease_expires_at timestamptz,
    reconciled_at timestamptz,
    result json,
    error bytea
);

CREATE INDEX ix_action_execution_lease_sweep ON action_execution (lease_expires_at)
    WHERE state IN ('dispatching', 'running');

CREATE TABLE action_executor_heartbeat (
    executor_id text PRIMARY KEY,
    started_at timestamptz NOT NULL,
    heartbeat_at timestamptz NOT NULL
);

-- Notifications

CREATE TABLE action_provider_progress (
    subscription_id uuid PRIMARY KEY,
    request_id uuid NOT NULL REFERENCES action_request ON DELETE CASCADE,
    through_sequence bigint NOT NULL CHECK (through_sequence >= 0),
    expires_at timestamptz NOT NULL
);

CREATE INDEX action_provider_progress_expiry ON action_provider_progress (expires_at);

CREATE TABLE action_push_subscription (
    endpoint text PRIMARY KEY,
    p256dh text NOT NULL,
    auth text NOT NULL,
    user_agent text,
    created_at timestamptz NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL
);

CREATE INDEX ix_action_push_subscription_operator_subject ON action_push_subscription (operator_subject);

CREATE TABLE action_push_delivery (
    request_id uuid REFERENCES action_request ON DELETE CASCADE,
    endpoint text REFERENCES action_push_subscription ON DELETE CASCADE,
    kind text NOT NULL,
    PRIMARY KEY (request_id, endpoint)
);

-- OAuth links to upstream MCP servers

CREATE TABLE mcp_linkage_flow (
    id uuid PRIMARY KEY,
    server_id text NOT NULL,
    state_hash text NOT NULL UNIQUE,
    verifier text NOT NULL,
    authorization_endpoint text NOT NULL,
    token_endpoint text NOT NULL,
    resource text,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    scopes json NOT NULL CONSTRAINT mcp_linkage_flow_scopes_json_not_null CHECK (scopes IS NOT NULL)
);

CREATE TABLE mcp_oauth_token_state (
    id uuid PRIMARY KEY,
    server_id text NOT NULL UNIQUE,
    access_token text NOT NULL,
    refresh_token text,
    token_type text NOT NULL,
    expires_at timestamptz,
    token_revision integer NOT NULL,
    updated_at timestamptz NOT NULL,
    refresh_claim_id uuid,
    refresh_claim_expires_at timestamptz,
    refresh_failure_count integer NOT NULL,
    refresh_failure_started_at timestamptz,
    refresh_failure_latest_at timestamptz,
    refresh_failure_action text,
    refresh_retry_at timestamptz,
    refresh_failure_error text,
    scope json NOT NULL CONSTRAINT mcp_oauth_token_state_scope_json_not_null CHECK (scope IS NOT NULL),
    CONSTRAINT mcp_oauth_token_state_refresh_failure_whole CHECK (
        (refresh_failure_action IS NULL) = (refresh_failure_error IS NULL)
    )
);

CREATE TABLE mcp_server_linkage (
    server_id text PRIMARY KEY,
    server_url text NOT NULL,
    revision integer NOT NULL,
    token_state_id uuid REFERENCES mcp_oauth_token_state ON DELETE SET NULL,
    token_endpoint text,
    resource text,
    linked_at timestamptz,
    linked_by_issuer text,
    linked_by_subject text,
    scopes json NOT NULL CONSTRAINT mcp_server_linkage_scopes_json_not_null CHECK (scopes IS NOT NULL),
    CONSTRAINT mcp_server_linkage_linked_by_whole CHECK ((linked_by_issuer IS NULL) = (linked_by_subject IS NULL))
);

-- Progress of background migrations. agentplane/postgres/background owns its shape (Set.CreateTable).
CREATE TABLE action_service_background_migration (
    name text PRIMARY KEY,
    cursor json,
    pass integer DEFAULT 1 NOT NULL CHECK (pass > 0),
    rows_done bigint DEFAULT 0 NOT NULL CHECK (rows_done >= 0),
    pass_skipped bigint DEFAULT 0 NOT NULL CHECK (pass_skipped >= 0),
    finished_at timestamptz,
    last_error text,
    holder uuid,
    lease_until timestamptz,
    generation bigint DEFAULT 0 NOT NULL
);
