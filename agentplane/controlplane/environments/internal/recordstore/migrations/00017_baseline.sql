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
        RAISE EXCEPTION 'environments v17 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

CREATE TABLE environment_template (
    name text NOT NULL,
    uid uuid NOT NULL,
    spec json NOT NULL,
    CONSTRAINT environment_template_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 253)))
);

CREATE TABLE environment_template_create_key (
    name text NOT NULL,
    caller text NOT NULL,
    key text,
    digest text NOT NULL,
    template_uid uuid NOT NULL,
    key_bytes bytea,
    CONSTRAINT environment_template_create_key_check CHECK ((num_nonnulls(key, key_bytes) = 1)),
    CONSTRAINT environment_template_create_key_key_bytes_check CHECK ((((octet_length(key_bytes) >= 1) AND (octet_length(key_bytes) <= 800)) AND (POSITION((decode('00'::text, 'hex'::text)) IN (key_bytes)) > 0))),
    CONSTRAINT environment_template_create_key_key_check CHECK (((char_length(key) >= 1) AND (char_length(key) <= 200)))
);

CREATE TABLE environment_volume (
    uid uuid NOT NULL,
    sandbox_uid uuid,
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
    CONSTRAINT environment_volume_allocation_revision_check CHECK ((allocation_revision >= 0)),
    CONSTRAINT environment_volume_capacity_bytes_check CHECK ((capacity_bytes > 0)),
    CONSTRAINT environment_volume_check CHECK (((sandbox_uid IS NULL) OR (NOT deleting))),
    CONSTRAINT environment_volume_check1 CHECK ((((layout = 'DirectoryTree'::text) AND (filesystem = ''::text)) OR ((layout = ANY (ARRAY['RawDiskImage'::text, 'BlockFilesystem'::text])) AND (filesystem = 'ext4'::text)))),
    CONSTRAINT environment_volume_purpose_check CHECK ((purpose = ANY (ARRAY['Workspace'::text, 'HarnessStore'::text]))),
    CONSTRAINT environment_volume_storage_class_check CHECK ((storage_class <> ''::text)),
    CONSTRAINT environment_volume_uid_check CHECK ((uid <> '00000000-0000-0000-0000-000000000000'::uuid))
);

CREATE TABLE environment_volume_kubernetes_claim (
    volume_uid uuid NOT NULL,
    namespace text NOT NULL,
    name text NOT NULL,
    claim_uid text NOT NULL,
    CONSTRAINT environment_volume_kubernetes_claim_claim_uid_check CHECK ((claim_uid <> ''::text)),
    CONSTRAINT environment_volume_kubernetes_claim_name_check CHECK ((name <> ''::text)),
    CONSTRAINT environment_volume_kubernetes_claim_namespace_check CHECK ((namespace <> ''::text))
);

CREATE TABLE runtime_assignment (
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

CREATE TABLE sandbox_record (
    uid uuid NOT NULL,
    namespace text NOT NULL,
    name text NOT NULL,
    object json NOT NULL,
    resource_version numeric NOT NULL,
    template_uid uuid,
    acting_identity_uid uuid,
    acting_identity_name text,
    CONSTRAINT runtime_assignment_only_in_columns CHECK ((((replace((object)::text, '\u0000'::text, '\u0001'::text))::json #> '{status,runtimeAssignment}'::text[]) IS NULL)),
    CONSTRAINT sandbox_record_check CHECK ((num_nonnulls(acting_identity_uid, acting_identity_name) = ANY (ARRAY[0, 2])))
);

CREATE SEQUENCE sandbox_record_version
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER TABLE ONLY environment_template_create_key
    ADD CONSTRAINT environment_template_create_key_name_caller_key_key_bytes_key UNIQUE NULLS NOT DISTINCT (name, caller, key, key_bytes);

ALTER TABLE ONLY environment_template
    ADD CONSTRAINT environment_template_pkey PRIMARY KEY (name);

ALTER TABLE ONLY environment_template
    ADD CONSTRAINT environment_template_uid_key UNIQUE (uid);

ALTER TABLE ONLY environment_volume_kubernetes_claim
    ADD CONSTRAINT environment_volume_kubernetes_claim_claim_uid_key UNIQUE (claim_uid);

ALTER TABLE ONLY environment_volume_kubernetes_claim
    ADD CONSTRAINT environment_volume_kubernetes_claim_pkey PRIMARY KEY (volume_uid);

ALTER TABLE ONLY environment_volume
    ADD CONSTRAINT environment_volume_pkey PRIMARY KEY (uid);

ALTER TABLE ONLY runtime_assignment
    ADD CONSTRAINT runtime_assignment_pkey PRIMARY KEY (environment_uid);

ALTER TABLE ONLY sandbox_record
    ADD CONSTRAINT sandbox_record_namespace_name_key UNIQUE (namespace, name);

ALTER TABLE ONLY sandbox_record
    ADD CONSTRAINT sandbox_record_pkey PRIMARY KEY (uid);

ALTER TABLE ONLY environment_volume_kubernetes_claim
    ADD CONSTRAINT environment_volume_kubernetes_claim_volume_uid_fkey FOREIGN KEY (volume_uid) REFERENCES environment_volume(uid);

ALTER TABLE ONLY environment_volume
    ADD CONSTRAINT environment_volume_sandbox_uid_fkey FOREIGN KEY (sandbox_uid) REFERENCES sandbox_record(uid) ON DELETE SET NULL;

ALTER TABLE ONLY runtime_assignment
    ADD CONSTRAINT runtime_assignment_environment_uid_fkey FOREIGN KEY (environment_uid) REFERENCES sandbox_record(uid) ON DELETE CASCADE;
