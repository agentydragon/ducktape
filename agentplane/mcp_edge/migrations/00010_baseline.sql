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

CREATE TABLE public.connection_enrollment (
    id uuid NOT NULL,
    handle_hash text NOT NULL,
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
    connection_id uuid,
    connection_version integer,
    caller_identity_name text,
    caller_identity_uid uuid,
    CONSTRAINT caller_identity_complete CHECK ((((caller_identity_name IS NULL) = (caller_identity_uid IS NULL)) AND (caller_identity_name IS DISTINCT FROM ''::text)))
);

CREATE TABLE public.external_connection (
    id uuid NOT NULL,
    display_name text NOT NULL,
    version integer NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    binding_version integer DEFAULT 0 NOT NULL,
    identity_binding_required boolean DEFAULT false NOT NULL,
    bound_identity_name text,
    bound_identity_uid uuid,
    CONSTRAINT bound_identity_complete CHECK ((((bound_identity_uid IS NOT NULL) OR (bound_identity_name IS NULL)) AND (bound_identity_name IS DISTINCT FROM ''::text)))
);

CREATE TABLE public.external_connection_grant (
    id uuid NOT NULL,
    connection_id uuid NOT NULL,
    revision integer NOT NULL,
    issuer text NOT NULL,
    client_id text NOT NULL,
    status text NOT NULL,
    created_at timestamptz NOT NULL,
    activated_at timestamptz,
    revoked_at timestamptz,
    original_identity_name text,
    original_identity_uid uuid,
    CONSTRAINT original_identity_complete CHECK ((((original_identity_uid IS NOT NULL) OR (original_identity_name IS NULL)) AND (original_identity_name IS DISTINCT FROM ''::text)))
);

CREATE TABLE public.oauth_authorization (
    id uuid NOT NULL,
    client_id text NOT NULL,
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL,
    state text,
    expires_at timestamptz NOT NULL,
    upstream_state_hash text NOT NULL,
    upstream_verifier text NOT NULL,
    code_hash text,
    signed_in_at timestamptz,
    upstream_expires_at timestamptz,
    upstream_refresh_token text,
    exchanged_at timestamptz,
    CONSTRAINT oauth_authorization_exchanged_after_sign_in CHECK (((exchanged_at IS NULL) OR (code_hash IS NOT NULL))),
    CONSTRAINT oauth_authorization_signed_in_whole CHECK ((((code_hash IS NULL) = (signed_in_at IS NULL)) AND ((code_hash IS NULL) = (upstream_expires_at IS NULL))))
);

CREATE TABLE public.oauth_registered_client (
    client_id text NOT NULL,
    metadata json NOT NULL,
    CONSTRAINT oauth_client_metadata_json_not_null CHECK ((metadata IS NOT NULL))
);

CREATE TABLE public.oauth_token (
    token_hash text NOT NULL,
    authorization_id uuid NOT NULL,
    kind text NOT NULL,
    expires_at timestamptz NOT NULL,
    rotated_at timestamptz,
    CONSTRAINT oauth_token_kind_check CHECK ((kind = ANY (ARRAY['access'::text, 'refresh'::text]))),
    CONSTRAINT oauth_token_rotated_refresh CHECK (((kind = 'refresh'::text) OR (rotated_at IS NULL)))
);

ALTER TABLE ONLY public.connection_enrollment
    ADD CONSTRAINT connection_enrollment_client_id_redirect_uri_code_challenge_key UNIQUE (client_id, redirect_uri, code_challenge);

ALTER TABLE ONLY public.connection_enrollment
    ADD CONSTRAINT connection_enrollment_handle_hash_key UNIQUE (handle_hash);

ALTER TABLE ONLY public.connection_enrollment
    ADD CONSTRAINT connection_enrollment_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_connection_grant
    ADD CONSTRAINT external_connection_grant_connection_id_revision_key UNIQUE (connection_id, revision);

ALTER TABLE ONLY public.external_connection_grant
    ADD CONSTRAINT external_connection_grant_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_connection
    ADD CONSTRAINT external_connection_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.oauth_authorization
    ADD CONSTRAINT oauth_authorization_code_hash_key UNIQUE (code_hash);

ALTER TABLE ONLY public.oauth_authorization
    ADD CONSTRAINT oauth_authorization_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.oauth_authorization
    ADD CONSTRAINT oauth_authorization_upstream_state_hash_key UNIQUE (upstream_state_hash);

ALTER TABLE ONLY public.oauth_registered_client
    ADD CONSTRAINT oauth_registered_client_pkey PRIMARY KEY (client_id);

ALTER TABLE ONLY public.oauth_token
    ADD CONSTRAINT oauth_token_pkey PRIMARY KEY (token_hash);

ALTER TABLE ONLY public.connection_enrollment
    ADD CONSTRAINT connection_enrollment_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.external_connection(id);

ALTER TABLE ONLY public.external_connection_grant
    ADD CONSTRAINT external_connection_grant_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.external_connection(id);

ALTER TABLE ONLY public.oauth_authorization
    ADD CONSTRAINT oauth_authorization_id_fkey FOREIGN KEY (id) REFERENCES public.connection_enrollment(id);

ALTER TABLE ONLY public.oauth_token
    ADD CONSTRAINT oauth_token_authorization_id_fkey FOREIGN KEY (authorization_id) REFERENCES public.oauth_authorization(id);
