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
        RAISE EXCEPTION 'policy_controller v31 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

-- +goose StatementBegin
CREATE FUNCTION public.check_role_pins() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    spec json;
BEGIN
    spec := policy_pin_spec(NEW.object);
    -- The controller can reorder fields when re-encoding a migrated grant.
    IF TG_OP = 'UPDATE' AND OLD.kind = NEW.kind
        AND policy_pin_spec(OLD.object)::jsonb = spec::jsonb THEN
        RETURN NEW;
    END IF;
    IF policy_uid_list(spec->'roleSetRefs') IS NOT TRUE
       OR spec->'roleSets' IS NOT NULL OR spec->'roleSetUids' IS NOT NULL THEN
        RAISE check_violation USING CONSTRAINT = 'service_account_grant_pins',
            MESSAGE = 'ServiceAccountGrant requires UID-only role set references';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.policy_binding_pinned(spec json, identity_uid uuid) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT (
        policy_uid_list(spec #> '{policySetRefs}')
        AND spec #> '{policySets}' IS NULL
        AND spec #> '{policySetUids}' IS NULL
        AND CASE WHEN identity_uid IS NULL THEN
            spec #> '{subject,identity}' IS NULL
            AND spec #>> '{subject,name}' <> ''
            AND spec #>> '{subject,namespace}' <> ''
        ELSE
            policy_uid_ref(spec #> '{subject,identity}')
            AND spec #>> '{subject,identity,uid}' = identity_uid::text
            AND spec #> '{subject,name}' IS NULL
            AND spec #> '{subject,namespace}' IS NULL
        END
    ) IS TRUE
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.policy_binding_project_expiry() RETURNS trigger
    LANGUAGE plpgsql
    AS $_$
DECLARE
    legacy_binding jsonb;
BEGIN
    IF NEW.kind <> 'PolicyBinding' THEN
        NEW.binding_expires_at := NULL;
    ELSIF NOT NEW.binding_projection_supplied THEN
        legacy_binding := NEW.object::jsonb;
        IF jsonb_path_exists(legacy_binding, '$.status.conditions[*] ? (@.type == "EgressReady")') THEN
            RAISE check_violation USING CONSTRAINT = 'policy_binding_egress_ready_retired';
        END IF;
        IF jsonb_path_exists(legacy_binding, '$.status.conditions[*] ? (@.type == "ActionsReady")') THEN
            RAISE check_violation USING CONSTRAINT = 'policy_binding_actions_ready_retired';
        END IF;
        NEW.binding_expires_at := (legacy_binding #>> '{spec,expiresAt}')::timestamptz;
    END IF;
    NEW.binding_projection_supplied := false;
    RETURN NEW;
END;
$_$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.policy_pin_spec(doc json) RETURNS json
    LANGUAGE sql IMMUTABLE STRICT
    AS $$
    SELECT regexp_replace(doc::text, '\\u(0000|[dD][89a-fA-F][0-9a-fA-F]{2})', '\\uFFFD', 'g')::json -> 'spec'
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.policy_uid_list(refs json) RETURNS boolean
    LANGUAGE sql IMMUTABLE STRICT
    AS $$
    SELECT CASE WHEN json_typeof(refs) = 'array' THEN
        json_array_length(refs) > 0 AND NOT EXISTS (
            SELECT FROM json_array_elements(refs) r WHERE policy_uid_ref(r) IS NOT TRUE
        )
    ELSE false END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.policy_uid_ref(ref json) RETURNS boolean
    LANGUAGE sql IMMUTABLE STRICT
    AS $_$
    SELECT CASE WHEN json_typeof(ref) = 'object' THEN
        (SELECT count(*) = 1 FROM json_object_keys(ref))
        AND json_typeof(ref->'uid') = 'string'
        AND ref->>'uid' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
        AND ref->>'uid' <> '00000000-0000-0000-0000-000000000000'
    ELSE false END
$_$;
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
    CONSTRAINT identity_claim_owner_kind_check CHECK ((owner_kind = ANY (ARRAY['sandbox'::text, 'session'::text, 'connection'::text])))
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
    object json NOT NULL,
    binding_expires_at timestamp with time zone,
    binding_projection_supplied boolean DEFAULT false NOT NULL,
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
    object json NOT NULL,
    CONSTRAINT workload_registration_json_required CHECK ((json_typeof(object) = 'object'::text)),
    CONSTRAINT workload_registration_live_subject_uid_required CHECK ((revoked OR (subject_identity_uid IS NOT NULL))),
    CONSTRAINT workload_registration_name_check CHECK ((name <> ''::text)),
    CONSTRAINT workload_registration_namespace_check CHECK ((namespace <> ''::text)),
    CONSTRAINT workload_registration_revision_check CHECK ((revision > 0)),
    CONSTRAINT workload_registration_subject_name_required CHECK ((subject_identity_name <> ''::text))
);

CREATE TABLE public.workload_registration_authority (
    singleton boolean DEFAULT true NOT NULL,
    epoch bigint NOT NULL,
    phase text NOT NULL,
    source_revision text DEFAULT ''::text NOT NULL,
    CONSTRAINT workload_registration_authority_epoch_check CHECK ((epoch > 0)),
    CONSTRAINT workload_registration_authority_phase_check CHECK ((phase = ANY (ARRAY['kubernetes'::text, 'postgres'::text, 'frozen'::text]))),
    CONSTRAINT workload_registration_authority_singleton_check CHECK (singleton)
);

CREATE TABLE public.workload_registration_issued_uri (
    uri text NOT NULL,
    registration_uid uuid NOT NULL
);

INSERT INTO public.identity_revision (singleton, revision) VALUES ('t','0');

INSERT INTO public.policy_revision (singleton, revision) VALUES ('t','0');

INSERT INTO public.workload_registration_authority (singleton, epoch, phase, source_revision) VALUES ('t','1','kubernetes','');

ALTER TABLE ONLY public.identity_claim
    ADD CONSTRAINT identity_claim_pkey PRIMARY KEY (identity_uid, owner_kind, claim_key);

ALTER TABLE ONLY public.identity
    ADD CONSTRAINT identity_idempotency_key_key UNIQUE (idempotency_key);

ALTER TABLE ONLY public.identity
    ADD CONSTRAINT identity_pkey PRIMARY KEY (uid);

ALTER TABLE ONLY public.identity_revision
    ADD CONSTRAINT identity_revision_pkey PRIMARY KEY (singleton);

ALTER TABLE public.policy_object
    ADD CONSTRAINT policy_binding_pins CHECK (
CASE
    WHEN (kind = 'PolicyBinding'::text) THEN public.policy_binding_pinned(public.policy_pin_spec(object), identity_uid)
    ELSE true
END) NOT VALID;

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

ALTER TABLE ONLY public.workload_registration_authority
    ADD CONSTRAINT workload_registration_authority_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.workload_registration_issued_uri
    ADD CONSTRAINT workload_registration_issued_uri_pkey PRIMARY KEY (uri);

ALTER TABLE ONLY public.workload_registration
    ADD CONSTRAINT workload_registration_pkey PRIMARY KEY (uid);

CREATE UNIQUE INDEX identity_live_name ON public.identity USING btree (name) WHERE (deleted_at IS NULL);

CREATE INDEX identity_revision_order ON public.identity USING btree (revision);

CREATE INDEX policy_object_identity ON public.policy_object USING btree (identity_uid) WHERE (identity_uid IS NOT NULL);

CREATE UNIQUE INDEX workload_registration_live_name ON public.workload_registration USING btree (namespace, name) WHERE (NOT revoked);

CREATE INDEX workload_registration_live_typed_subject ON public.workload_registration USING btree (subject_identity_name, subject_identity_uid) WHERE (NOT revoked);

CREATE TRIGGER policy_binding_project_expiry BEFORE INSERT OR UPDATE OF object, kind ON public.policy_object FOR EACH ROW EXECUTE FUNCTION public.policy_binding_project_expiry();

CREATE TRIGGER service_account_grant_pins BEFORE INSERT OR UPDATE OF object, kind ON public.policy_object FOR EACH ROW WHEN ((new.kind = 'ServiceAccountGrant'::text)) EXECUTE FUNCTION public.check_role_pins();

ALTER TABLE ONLY public.identity_claim
    ADD CONSTRAINT identity_claim_identity_uid_fkey FOREIGN KEY (identity_uid) REFERENCES public.identity(uid);

ALTER TABLE ONLY public.policy_object
    ADD CONSTRAINT policy_object_identity_uid_fkey FOREIGN KEY (identity_uid) REFERENCES public.identity(uid);

ALTER TABLE ONLY public.workload_registration_issued_uri
    ADD CONSTRAINT workload_registration_issued_uri_registration_uid_fkey FOREIGN KEY (registration_uid) REFERENCES public.workload_registration(uid);
