-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM mcp_edge_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('mcp_edge_goose_version', 'mcp_edge_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'mcp_edge baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

-- Connections of external MCP clients, and the Identity each acts as

CREATE TABLE external_connection (
    id uuid PRIMARY KEY,
    display_name text NOT NULL,
    version integer NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    binding_version integer DEFAULT 0 NOT NULL,
    identity_binding_required boolean DEFAULT false NOT NULL,
    bound_identity_name text,
    bound_identity_uid uuid,
    CONSTRAINT bound_identity_complete CHECK (
        (bound_identity_uid IS NOT NULL OR bound_identity_name IS NULL)
        AND bound_identity_name IS DISTINCT FROM ''
    )
);

CREATE TABLE external_connection_grant (
    id uuid PRIMARY KEY,
    connection_id uuid NOT NULL REFERENCES external_connection,
    revision integer NOT NULL,
    issuer text NOT NULL,
    client_id text NOT NULL,
    status text NOT NULL,
    created_at timestamptz NOT NULL,
    activated_at timestamptz,
    revoked_at timestamptz,
    original_identity_name text,
    original_identity_uid uuid,
    UNIQUE (connection_id, revision),
    CONSTRAINT original_identity_complete CHECK (
        (original_identity_uid IS NOT NULL OR original_identity_name IS NULL)
        AND original_identity_name IS DISTINCT FROM ''
    )
);

CREATE TABLE connection_enrollment (
    id uuid PRIMARY KEY,
    handle_hash text NOT NULL UNIQUE,
    issuer text NOT NULL,
    client_id text NOT NULL,
    client_name text,
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL,
    upstream_url text NOT NULL,
    expires_at timestamptz NOT NULL,
    version integer NOT NULL,
    operator_issuer text,
    operator_subject text,
    verdict text,
    display_name text,
    exchange_claimed_at timestamptz,
    connection_id uuid REFERENCES external_connection,
    connection_version integer,
    caller_identity_name text,
    caller_identity_uid uuid,
    UNIQUE (client_id, redirect_uri, code_challenge),
    CONSTRAINT caller_identity_complete CHECK (
        (caller_identity_name IS NULL) = (caller_identity_uid IS NULL)
        AND caller_identity_name IS DISTINCT FROM ''
    )
);

-- The edge's own OAuth server

CREATE TABLE oauth_registered_client (
    client_id text PRIMARY KEY,
    metadata json NOT NULL CONSTRAINT oauth_client_metadata_json_not_null CHECK (metadata IS NOT NULL)
);

-- Shares its ID with the enrollment it completes.
CREATE TABLE oauth_authorization (
    id uuid PRIMARY KEY REFERENCES connection_enrollment,
    client_id text NOT NULL,
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL,
    state text,
    expires_at timestamptz NOT NULL,
    upstream_state_hash text NOT NULL UNIQUE,
    upstream_verifier text NOT NULL,
    code_hash text UNIQUE,
    signed_in_at timestamptz,
    upstream_expires_at timestamptz,
    upstream_refresh_token text,
    exchanged_at timestamptz,
    CONSTRAINT oauth_authorization_signed_in_whole CHECK (
        (code_hash IS NULL) = (signed_in_at IS NULL) AND (code_hash IS NULL) = (upstream_expires_at IS NULL)
    ),
    CONSTRAINT oauth_authorization_exchanged_after_sign_in CHECK (exchanged_at IS NULL OR code_hash IS NOT NULL)
);

CREATE TABLE oauth_token (
    token_hash text PRIMARY KEY,
    authorization_id uuid NOT NULL REFERENCES oauth_authorization,
    kind text NOT NULL CHECK (kind IN ('access', 'refresh')),
    expires_at timestamptz NOT NULL,
    rotated_at timestamptz,
    CONSTRAINT oauth_token_rotated_refresh CHECK (kind = 'refresh' OR rotated_at IS NULL)
);
