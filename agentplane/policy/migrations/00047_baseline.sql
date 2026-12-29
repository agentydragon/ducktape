-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM policy_controller_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('policy_controller_goose_version', 'policy_controller_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'policy_controller v47 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

-- +goose StatementBegin
CREATE FUNCTION public.stored_claim_kind(kind text) RETURNS text
    LANGUAGE sql STABLE STRICT
    RETURN CASE WHEN (kind = 'sandbox'::text) THEN 'environment'::text ELSE kind END;
-- +goose StatementEnd

CREATE TABLE public.identity (
    uid uuid NOT NULL,
    name text NOT NULL,
    description text NOT NULL,
    idempotency_key text,
    request_digest text,
    revision bigint NOT NULL,
    created_at timestamp with time zone NOT NULL,
    deleted_at timestamp with time zone,
    CONSTRAINT identity_check CHECK (((idempotency_key IS NULL) = (request_digest IS NULL))),
    CONSTRAINT identity_idempotency_key_check CHECK (((char_length(idempotency_key) >= 1) AND (char_length(idempotency_key) <= 200))),
    CONSTRAINT identity_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 253))),
    CONSTRAINT identity_revision_check CHECK ((revision >= 1))
);

CREATE TABLE public.identity_claim (
    identity_uid uuid NOT NULL,
    owner_kind text NOT NULL,
    claim_key text NOT NULL,
    registered_at timestamp with time zone NOT NULL,
    CONSTRAINT identity_claim_claim_key_check CHECK ((claim_key <> ''::text)),
    CONSTRAINT identity_claim_owner_kind_check CHECK ((owner_kind = ANY (ARRAY['environment'::text, 'session'::text, 'connection'::text])))
);

CREATE TABLE public.identity_revision (
    singleton boolean DEFAULT true NOT NULL,
    revision bigint NOT NULL,
    CONSTRAINT identity_revision_revision_check CHECK ((revision >= 0)),
    CONSTRAINT identity_revision_singleton_check CHECK (singleton)
);

CREATE TABLE public.policy_create_key (
    kind text NOT NULL,
    name text NOT NULL,
    caller text NOT NULL,
    key text NOT NULL,
    digest text NOT NULL,
    record_uid uuid NOT NULL,
    CONSTRAINT policy_create_key_key_check CHECK (((char_length(key) >= 1) AND (char_length(key) <= 200))),
    CONSTRAINT policy_create_key_kind_check CHECK ((kind = ANY (ARRAY['PolicyBinding'::text, 'PolicySet'::text, 'ManagedServiceAccount'::text, 'ServiceAccountGrant'::text, 'KubernetesRoleSet'::text, 'EgressCredential'::text])))
);

CREATE TABLE public.policy_object (
    kind text NOT NULL,
    name text NOT NULL,
    uid uuid NOT NULL,
    revision bigint NOT NULL,
    identity_uid uuid,
    identity_owned boolean DEFAULT false NOT NULL,
    binding_expires_at timestamp with time zone,
    record bytea NOT NULL,
    CONSTRAINT policy_object_check CHECK (((identity_uid IS NULL) OR (kind = 'PolicyBinding'::text))),
    CONSTRAINT policy_object_check1 CHECK (((NOT identity_owned) OR (identity_uid IS NOT NULL))),
    CONSTRAINT policy_object_kind_check CHECK ((kind = ANY (ARRAY['PolicyBinding'::text, 'PolicySet'::text, 'ManagedServiceAccount'::text, 'ServiceAccountGrant'::text, 'KubernetesRoleSet'::text, 'EgressCredential'::text]))),
    CONSTRAINT policy_object_no_managed_accounts CHECK ((kind <> 'ManagedServiceAccount'::text))
);

CREATE TABLE public.policy_revision (
    singleton boolean DEFAULT true NOT NULL,
    revision bigint NOT NULL,
    CONSTRAINT policy_revision_revision_check CHECK ((revision >= 0)),
    CONSTRAINT policy_revision_singleton_check CHECK (singleton)
);

CREATE TABLE public.singleton_lease (
    name text NOT NULL,
    holder uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT singleton_lease_name_check CHECK ((name <> ''::text))
);

CREATE TABLE public.workload_registration (
    namespace text NOT NULL,
    name text NOT NULL,
    uid uuid NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    revoked boolean DEFAULT false NOT NULL,
    subject_identity_name text NOT NULL,
    subject_identity_uid uuid,
    generation bigint,
    environment_name text,
    environment_uid text,
    action_box_identity_name text,
    action_box_identity_uid text,
    standing_declaration_uid text,
    vmi_uid text,
    pod_name text,
    pod_uid text,
    observed_generation bigint,
    credential_id text,
    secret_name text,
    accepted_pod_uid text,
    accepted_vmi_uid text,
    ready boolean,
    ready_reason text,
    ready_message text,
    CONSTRAINT workload_registration_action_box CHECK ((((action_box_identity_name IS NULL) = (action_box_identity_uid IS NULL)) AND (action_box_identity_name <> ''::text) AND (action_box_identity_uid <> ''::text))),
    CONSTRAINT workload_registration_environment CHECK ((((environment_name IS NULL) = (environment_uid IS NULL)) AND (environment_name <> ''::text) AND (environment_uid <> ''::text))),
    CONSTRAINT workload_registration_generation CHECK ((revoked OR (generation > 0))),
    CONSTRAINT workload_registration_live_subject_uid_required CHECK ((revoked OR (subject_identity_uid IS NOT NULL))),
    CONSTRAINT workload_registration_name_check CHECK ((name <> ''::text)),
    CONSTRAINT workload_registration_namespace_check CHECK ((namespace <> ''::text)),
    CONSTRAINT workload_registration_one_holder CHECK ((revoked OR (num_nonnulls(environment_uid, action_box_identity_uid, standing_declaration_uid) = 1))),
    CONSTRAINT workload_registration_pod CHECK ((((pod_name IS NULL) = (pod_uid IS NULL)) AND (pod_name <> ''::text) AND (pod_uid <> ''::text) AND (vmi_uid <> ''::text))),
    CONSTRAINT workload_registration_report CHECK (((observed_generation > 0) AND (credential_id <> ''::text) AND (secret_name <> ''::text) AND (accepted_pod_uid <> ''::text) AND (accepted_vmi_uid <> ''::text) AND (num_nonnulls(accepted_pod_uid, accepted_vmi_uid) <= 1) AND ((ready IS NULL) = (ready_reason IS NULL)) AND ((ready IS NULL) = (ready_message IS NULL)) AND (ready_reason <> ''::text))),
    CONSTRAINT workload_registration_revision_check CHECK ((revision > 0)),
    CONSTRAINT workload_registration_standing CHECK ((standing_declaration_uid <> ''::text)),
    CONSTRAINT workload_registration_subject_name_required CHECK ((subject_identity_name <> ''::text))
);

CREATE TABLE public.workload_registration_issued_uri (
    uri text NOT NULL,
    registration_uid uuid NOT NULL
);

INSERT INTO public.identity_revision (singleton, revision) VALUES (true, 0);

INSERT INTO public.policy_revision (singleton, revision) VALUES (true, 0);

ALTER TABLE ONLY public.identity_claim
    ADD CONSTRAINT identity_claim_pkey PRIMARY KEY (identity_uid, owner_kind, claim_key);

ALTER TABLE ONLY public.identity
    ADD CONSTRAINT identity_idempotency_key_key UNIQUE (idempotency_key);

ALTER TABLE ONLY public.identity
    ADD CONSTRAINT identity_pkey PRIMARY KEY (uid);

ALTER TABLE ONLY public.identity_revision
    ADD CONSTRAINT identity_revision_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.policy_create_key
    ADD CONSTRAINT policy_create_key_pkey PRIMARY KEY (kind, name, caller, key);

ALTER TABLE ONLY public.policy_object
    ADD CONSTRAINT policy_object_pkey PRIMARY KEY (kind, name);

ALTER TABLE ONLY public.policy_object
    ADD CONSTRAINT policy_object_uid_key UNIQUE (uid);

ALTER TABLE ONLY public.policy_revision
    ADD CONSTRAINT policy_revision_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.singleton_lease
    ADD CONSTRAINT singleton_lease_pkey PRIMARY KEY (name);

ALTER TABLE ONLY public.workload_registration_issued_uri
    ADD CONSTRAINT workload_registration_issued_uri_pkey PRIMARY KEY (uri);

ALTER TABLE ONLY public.workload_registration
    ADD CONSTRAINT workload_registration_pkey PRIMARY KEY (uid);

CREATE UNIQUE INDEX identity_live_name ON public.identity USING btree (name) WHERE (deleted_at IS NULL);

CREATE INDEX identity_revision_order ON public.identity USING btree (revision);

CREATE INDEX policy_object_identity ON public.policy_object USING btree (identity_uid) WHERE (identity_uid IS NOT NULL);

CREATE UNIQUE INDEX workload_registration_live_name ON public.workload_registration USING btree (namespace, name) WHERE (NOT revoked);

CREATE INDEX workload_registration_live_typed_subject ON public.workload_registration USING btree (subject_identity_name, subject_identity_uid) WHERE (NOT revoked);

ALTER TABLE ONLY public.identity_claim
    ADD CONSTRAINT identity_claim_identity_uid_fkey FOREIGN KEY (identity_uid) REFERENCES public.identity(uid);

ALTER TABLE ONLY public.policy_object
    ADD CONSTRAINT policy_object_identity_uid_fkey FOREIGN KEY (identity_uid) REFERENCES public.identity(uid);

ALTER TABLE ONLY public.workload_registration_issued_uri
    ADD CONSTRAINT workload_registration_issued_uri_registration_uid_fkey FOREIGN KEY (registration_uid) REFERENCES public.workload_registration(uid);
