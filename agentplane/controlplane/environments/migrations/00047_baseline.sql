-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM environments_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('environments_goose_version', 'environments_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'environments v47 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

CREATE TYPE public.firecracker_suspend_step AS ENUM (
    'Preparing',
    'Checkpointing',
    'Resuming',
    'Released'
);

CREATE SEQUENCE public.environment_record_version
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

-- +goose StatementBegin
CREATE FUNCTION public.next_environment_version() RETURNS bigint
    LANGUAGE sql
    RETURN nextval('public.environment_record_version'::regclass);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.notify_volume_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_TABLE_NAME = 'environment_volume' THEN
        PERFORM pg_notify('environment_volume_changes', NEW.uid::text);
    ELSE
        PERFORM pg_notify('environment_volume_changes', NEW.volume_uid::text);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TABLE public.environment_child_create (
    environment_uid uuid CONSTRAINT sandbox_child_create_sandbox_uid_not_null NOT NULL,
    attempt uuid CONSTRAINT sandbox_child_create_attempt_not_null NOT NULL,
    kind text CONSTRAINT sandbox_child_create_kind_not_null NOT NULL,
    name text CONSTRAINT sandbox_child_create_name_not_null NOT NULL,
    started_at timestamptz DEFAULT clock_timestamp() CONSTRAINT sandbox_child_create_started_at_not_null NOT NULL
);

CREATE TABLE public.environment_create_receipt (
    environment_uid uuid NOT NULL,
    creator_spiffe_id text NOT NULL,
    initial_identity_uid uuid NOT NULL,
    request_proto bytea NOT NULL
);

CREATE TABLE public.environment_firecracker_suspend (
    environment_uid uuid NOT NULL,
    generation bigint NOT NULL,
    idle_since timestamptz NOT NULL,
    step public.firecracker_suspend_step NOT NULL
);

CREATE TABLE public.environment_idle_blocker (
    environment_uid uuid NOT NULL,
    reason text NOT NULL,
    session_id text
);

CREATE TABLE public.environment_inbox_tag (
    environment_uid uuid NOT NULL,
    tag bytea NOT NULL
);

CREATE TABLE public.environment_lifecycle (
    environment_uid uuid NOT NULL,
    idle_hold_generation bigint,
    idle_suspend_at timestamptz,
    incarnation_name text,
    incarnation_uid text,
    quiesced_incarnation_uid text,
    quiesce_target_uid text,
    quiesce_attempted_at timestamptz,
    stop_acknowledged boolean NOT NULL,
    quiescing boolean NOT NULL,
    deletion_sessions_sealed boolean NOT NULL,
    teardown_started boolean NOT NULL,
    stopped_confirmed boolean NOT NULL,
    CONSTRAINT environment_lifecycle_check CHECK (((incarnation_name IS NULL) = (incarnation_uid IS NULL))),
    CONSTRAINT environment_lifecycle_check1 CHECK (((quiesce_target_uid IS NULL) = (quiesce_attempted_at IS NULL)))
);

CREATE TABLE public.environment_owned_claim (
    environment_uid uuid NOT NULL,
    purpose text NOT NULL,
    claim_name text NOT NULL,
    claim_uid text NOT NULL,
    layout text NOT NULL,
    filesystem text NOT NULL,
    CONSTRAINT environment_owned_claim_purpose_check CHECK ((purpose = ANY (ARRAY['State'::text, 'Workspace'::text, 'Runtime'::text])))
);

CREATE TABLE public.environment_record (
    uid uuid CONSTRAINT sandbox_record_uid_not_null NOT NULL,
    namespace text CONSTRAINT sandbox_record_namespace_not_null NOT NULL,
    name text CONSTRAINT sandbox_record_name_not_null NOT NULL,
    resource_version numeric CONSTRAINT sandbox_record_resource_version_not_null NOT NULL,
    acting_identity_uid uuid,
    acting_identity_name text,
    controller_owner text,
    controller_until timestamptz,
    backend_proto bytea,
    CONSTRAINT controller_ownership_pair CHECK (((controller_owner IS NULL) = (controller_until IS NULL))),
    CONSTRAINT environment_record_check CHECK ((num_nonnulls(acting_identity_uid, acting_identity_name) = ANY (ARRAY[0, 2])))
);

CREATE TABLE public.environment_record_details (
    environment_uid uuid NOT NULL,
    details_proto bytea NOT NULL
);

CREATE TABLE public.environment_runner_credential (
    environment_uid uuid NOT NULL,
    pod_uid text,
    last_vmi_uid text,
    is_vm boolean NOT NULL
);

CREATE TABLE public.environment_spec (
    environment_uid uuid NOT NULL,
    created_at timestamptz,
    delete_requested_at timestamptz,
    spec_generation bigint NOT NULL,
    preset text,
    claim_id text,
    desired_running boolean NOT NULL,
    wake_on_send boolean NOT NULL,
    allow_service_account_resume boolean NOT NULL,
    wake_generation bigint NOT NULL,
    idle_suspend_after_ns bigint,
    scope_runtime_state boolean NOT NULL
);

CREATE TABLE public.environment_volume (
    uid uuid NOT NULL,
    environment_uid uuid,
    deleting boolean DEFAULT false NOT NULL,
    retired boolean DEFAULT false NOT NULL,
    purpose text NOT NULL,
    storage_class text NOT NULL,
    capacity_bytes bigint NOT NULL,
    layout text NOT NULL,
    filesystem text NOT NULL,
    provision_id uuid DEFAULT gen_random_uuid(),
    allocation_revision bigint DEFAULT 0 NOT NULL,
    allocation_started_at timestamp with time zone,
    allocation_uncertain boolean DEFAULT false NOT NULL,
    pool_uid uuid,
    CONSTRAINT environment_volume_allocation_revision_check CHECK ((allocation_revision >= 0)),
    CONSTRAINT environment_volume_capacity_bytes_check CHECK ((capacity_bytes > 0)),
    CONSTRAINT environment_volume_check CHECK (((environment_uid IS NULL) OR (NOT deleting))),
    CONSTRAINT environment_volume_check1 CHECK ((((layout = 'DirectoryTree'::text) AND (filesystem = ''::text)) OR ((layout = ANY (ARRAY['RawDiskImage'::text, 'BlockFilesystem'::text])) AND (filesystem = 'ext4'::text)))),
    CONSTRAINT environment_volume_purpose_check CHECK ((purpose = ANY (ARRAY['Workspace'::text, 'HarnessStore'::text]))),
    CONSTRAINT environment_volume_storage_class_check CHECK ((storage_class <> ''::text)),
    CONSTRAINT environment_volume_uid_check CHECK ((uid <> '00000000-0000-0000-0000-000000000000'::uuid))
);

CREATE TABLE public.environment_volume_kubernetes_claim (
    volume_uid uuid NOT NULL,
    namespace text NOT NULL,
    name text NOT NULL,
    claim_uid text NOT NULL,
    CONSTRAINT environment_volume_kubernetes_claim_claim_uid_check CHECK ((claim_uid <> ''::text)),
    CONSTRAINT environment_volume_kubernetes_claim_name_check CHECK ((name <> ''::text)),
    CONSTRAINT environment_volume_kubernetes_claim_namespace_check CHECK ((namespace <> ''::text))
);

CREATE TABLE public.runtime_assignment (
    environment_uid uuid NOT NULL,
    generation bigint NOT NULL,
    incarnation_uid text,
    host text,
    port integer,
    expected_peer_uri text,
    admission text NOT NULL,
    accepted_boot_id text,
    CONSTRAINT runtime_assignment_admission_check CHECK ((admission = ANY (ARRAY['UNSPECIFIED'::text, 'OBSERVE_ONLY'::text, 'SERVING'::text, 'DRAINING'::text]))),
    CONSTRAINT runtime_assignment_check CHECK (((incarnation_uid IS NOT NULL) OR ((host IS NULL) AND (port IS NULL) AND (expected_peer_uri IS NULL) AND (accepted_boot_id IS NULL)))),
    CONSTRAINT runtime_assignment_generation_check CHECK ((generation >= 0)),
    CONSTRAINT runtime_assignment_port_check CHECK (((port >= 1) AND (port <= 65535)))
);

CREATE TABLE public.storage_pool (
    uid uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    ceiling_bytes bigint,
    initial_ceiling_bytes bigint,
    caller text NOT NULL,
    create_key bytea NOT NULL,
    retired boolean DEFAULT false NOT NULL,
    CONSTRAINT storage_pool_ceiling_bytes_check CHECK ((ceiling_bytes >= 0))
);

CREATE TABLE public.storage_pool_kubernetes (
    pool_uid uuid NOT NULL,
    storage_class text NOT NULL,
    CONSTRAINT storage_pool_kubernetes_storage_class_check CHECK ((storage_class <> ''::text))
);

ALTER TABLE ONLY public.environment_child_create
    ADD CONSTRAINT environment_child_create_attempt_key UNIQUE (attempt);

ALTER TABLE ONLY public.environment_child_create
    ADD CONSTRAINT environment_child_create_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.environment_create_receipt
    ADD CONSTRAINT environment_create_receipt_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.environment_firecracker_suspend
    ADD CONSTRAINT environment_firecracker_suspend_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.environment_idle_blocker
    ADD CONSTRAINT environment_idle_blocker_environment_uid_reason_session_id_key UNIQUE NULLS NOT DISTINCT (environment_uid, reason, session_id);

ALTER TABLE ONLY public.environment_inbox_tag
    ADD CONSTRAINT environment_inbox_tag_pkey PRIMARY KEY (environment_uid, tag);

ALTER TABLE ONLY public.environment_lifecycle
    ADD CONSTRAINT environment_lifecycle_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.environment_owned_claim
    ADD CONSTRAINT environment_owned_claim_pkey PRIMARY KEY (environment_uid, purpose);

ALTER TABLE ONLY public.environment_record_details
    ADD CONSTRAINT environment_record_details_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.environment_record
    ADD CONSTRAINT environment_record_namespace_name_key UNIQUE (namespace, name);

ALTER TABLE ONLY public.environment_record
    ADD CONSTRAINT environment_record_pkey PRIMARY KEY (uid);

ALTER TABLE ONLY public.environment_runner_credential
    ADD CONSTRAINT environment_runner_credential_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.environment_spec
    ADD CONSTRAINT environment_spec_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.environment_volume_kubernetes_claim
    ADD CONSTRAINT environment_volume_kubernetes_claim_claim_uid_key UNIQUE (claim_uid);

ALTER TABLE ONLY public.environment_volume_kubernetes_claim
    ADD CONSTRAINT environment_volume_kubernetes_claim_pkey PRIMARY KEY (volume_uid);

ALTER TABLE ONLY public.environment_volume
    ADD CONSTRAINT environment_volume_pkey PRIMARY KEY (uid);

ALTER TABLE ONLY public.runtime_assignment
    ADD CONSTRAINT runtime_assignment_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY public.storage_pool
    ADD CONSTRAINT storage_pool_caller_create_key_key UNIQUE (caller, create_key);

ALTER TABLE ONLY public.storage_pool_kubernetes
    ADD CONSTRAINT storage_pool_kubernetes_pkey PRIMARY KEY (pool_uid);

ALTER TABLE ONLY public.storage_pool
    ADD CONSTRAINT storage_pool_pkey PRIMARY KEY (uid);

CREATE INDEX active_pool_volumes ON public.environment_volume USING btree (pool_uid) WHERE ((NOT retired) AND (pool_uid IS NOT NULL));

CREATE UNIQUE INDEX storage_pool_live_name ON public.storage_pool USING btree (name) WHERE (NOT retired);

CREATE TRIGGER volume_change AFTER INSERT OR UPDATE OF environment_uid, deleting, retired ON public.environment_volume FOR EACH ROW EXECUTE FUNCTION public.notify_volume_change();

CREATE TRIGGER volume_claim_change AFTER INSERT ON public.environment_volume_kubernetes_claim FOR EACH ROW EXECUTE FUNCTION public.notify_volume_change();

ALTER TABLE ONLY public.environment_child_create
    ADD CONSTRAINT environment_child_create_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_record(uid) ON DELETE RESTRICT;

ALTER TABLE ONLY public.environment_create_receipt
    ADD CONSTRAINT environment_create_receipt_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_record(uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_firecracker_suspend
    ADD CONSTRAINT environment_firecracker_suspend_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_spec(environment_uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_idle_blocker
    ADD CONSTRAINT environment_idle_blocker_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_spec(environment_uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_inbox_tag
    ADD CONSTRAINT environment_inbox_tag_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_spec(environment_uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_lifecycle
    ADD CONSTRAINT environment_lifecycle_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_spec(environment_uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_owned_claim
    ADD CONSTRAINT environment_owned_claim_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_spec(environment_uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_record_details
    ADD CONSTRAINT environment_record_details_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_spec(environment_uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_runner_credential
    ADD CONSTRAINT environment_runner_credential_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_spec(environment_uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_spec
    ADD CONSTRAINT environment_spec_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_record(uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.environment_volume
    ADD CONSTRAINT environment_volume_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_record(uid) ON DELETE SET NULL;

ALTER TABLE ONLY public.environment_volume_kubernetes_claim
    ADD CONSTRAINT environment_volume_kubernetes_claim_volume_uid_fkey FOREIGN KEY (volume_uid) REFERENCES public.environment_volume(uid);

ALTER TABLE ONLY public.environment_volume
    ADD CONSTRAINT environment_volume_pool_uid_fkey FOREIGN KEY (pool_uid) REFERENCES public.storage_pool(uid);

ALTER TABLE ONLY public.runtime_assignment
    ADD CONSTRAINT runtime_assignment_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES public.environment_record(uid) ON DELETE CASCADE;

ALTER TABLE ONLY public.storage_pool_kubernetes
    ADD CONSTRAINT storage_pool_kubernetes_pool_uid_fkey FOREIGN KEY (pool_uid) REFERENCES public.storage_pool(uid);
