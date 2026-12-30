-- +goose Up
-- Databases already at this version skip the baseline. It builds only empty ones and never upgrades an older one.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM environments_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('environments_goose_version', 'environments_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'environments v55 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

CREATE SEQUENCE environment_record_version;

-- +goose StatementBegin
CREATE FUNCTION next_environment_version() RETURNS bigint
    LANGUAGE sql
    RETURN nextval('environment_record_version'::regclass);
-- +goose StatementEnd

CREATE TABLE environment_record (
    uid uuid PRIMARY KEY,
    namespace text NOT NULL,
    name text NOT NULL,
    resource_version numeric NOT NULL,
    acting_identity_uid uuid,
    controller_owner text,
    controller_until timestamptz,
    backend_proto bytea,
    UNIQUE (namespace, name),
    CONSTRAINT controller_ownership_pair CHECK ((controller_owner IS NULL) = (controller_until IS NULL))
);

CREATE TABLE environment_create_receipt (
    environment_uid uuid PRIMARY KEY REFERENCES environment_record ON DELETE CASCADE,
    creator_spiffe_id text NOT NULL,
    initial_identity_uid uuid NOT NULL,
    request_proto bytea NOT NULL
);

CREATE TABLE environment_spec (
    environment_uid uuid PRIMARY KEY REFERENCES environment_record ON DELETE CASCADE,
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

CREATE TABLE environment_record_details (
    environment_uid uuid PRIMARY KEY REFERENCES environment_spec ON DELETE CASCADE,
    details_proto bytea NOT NULL
);

CREATE TABLE environment_lifecycle (
    environment_uid uuid PRIMARY KEY REFERENCES environment_spec ON DELETE CASCADE,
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
    CHECK ((incarnation_name IS NULL) = (incarnation_uid IS NULL)),
    CHECK ((quiesce_target_uid IS NULL) = (quiesce_attempted_at IS NULL))
);

CREATE TABLE environment_idle_blocker (
    environment_uid uuid NOT NULL REFERENCES environment_spec ON DELETE CASCADE,
    reason text NOT NULL,
    session_id text,
    UNIQUE NULLS NOT DISTINCT (environment_uid, reason, session_id)
);

CREATE TYPE firecracker_suspend_step AS ENUM ('Preparing', 'Checkpointing', 'Resuming', 'Released');

CREATE TABLE environment_firecracker_suspend (
    environment_uid uuid PRIMARY KEY REFERENCES environment_spec ON DELETE CASCADE,
    generation bigint NOT NULL,
    idle_since timestamptz NOT NULL,
    step firecracker_suspend_step NOT NULL
);

-- A Kubernetes create whose outcome is not yet known. It must settle before the Environment's record can go.
CREATE TABLE environment_child_create (
    environment_uid uuid PRIMARY KEY REFERENCES environment_record ON DELETE RESTRICT,
    attempt uuid NOT NULL UNIQUE,
    kind text NOT NULL,
    name text NOT NULL,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE environment_runner_credential (
    environment_uid uuid PRIMARY KEY REFERENCES environment_spec ON DELETE CASCADE,
    pod_uid text,
    last_vmi_uid text,
    is_vm boolean NOT NULL
);

CREATE TABLE runtime_assignment (
    environment_uid uuid PRIMARY KEY REFERENCES environment_record ON DELETE CASCADE,
    generation bigint NOT NULL CHECK (generation >= 0),
    incarnation_uid text,
    host text,
    port integer CHECK (port BETWEEN 1 AND 65535),
    expected_peer_uri text,
    admission text NOT NULL CHECK (admission IN ('UNSPECIFIED', 'OBSERVE_ONLY', 'SERVING', 'DRAINING')),
    accepted_boot_id text,
    CHECK (incarnation_uid IS NOT NULL
        OR (host IS NULL AND port IS NULL AND expected_peer_uri IS NULL AND accepted_boot_id IS NULL))
);

CREATE TABLE storage_pool (
    uid uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    ceiling_bytes bigint CHECK (ceiling_bytes >= 0),
    initial_ceiling_bytes bigint,
    caller text NOT NULL,
    create_key bytea NOT NULL,
    retired boolean NOT NULL DEFAULT false,
    UNIQUE (caller, create_key)
);

CREATE UNIQUE INDEX storage_pool_live_name ON storage_pool (name) WHERE NOT retired;

CREATE TABLE storage_pool_kubernetes (
    pool_uid uuid PRIMARY KEY REFERENCES storage_pool,
    storage_class text NOT NULL CHECK (storage_class <> '')
);

-- Retired rows stay to reserve their UIDs.
CREATE TABLE environment_volume (
    uid uuid PRIMARY KEY CHECK (uid <> '00000000-0000-0000-0000-000000000000'),
    environment_uid uuid REFERENCES environment_record ON DELETE SET NULL,
    deleting boolean NOT NULL DEFAULT false,
    retired boolean NOT NULL DEFAULT false,
    purpose text NOT NULL CHECK (purpose IN ('Workspace', 'HarnessStore')),
    storage_class text NOT NULL CHECK (storage_class <> ''),
    capacity_bytes bigint NOT NULL CHECK (capacity_bytes > 0),
    layout text NOT NULL,
    filesystem text NOT NULL,
    provision_id uuid DEFAULT gen_random_uuid(),
    allocation_revision bigint NOT NULL DEFAULT 0 CHECK (allocation_revision >= 0),
    allocation_started_at timestamptz,
    allocation_uncertain boolean NOT NULL DEFAULT false,
    pool_uid uuid NOT NULL REFERENCES storage_pool,
    CHECK (environment_uid IS NULL OR NOT deleting),
    CHECK ((layout = 'DirectoryTree' AND filesystem = '')
        OR (layout IN ('RawDiskImage', 'BlockFilesystem') AND filesystem = 'ext4'))
);

CREATE INDEX active_pool_volumes ON environment_volume (pool_uid) WHERE NOT retired AND pool_uid IS NOT NULL;

CREATE TABLE environment_volume_kubernetes_claim (
    volume_uid uuid PRIMARY KEY REFERENCES environment_volume,
    namespace text NOT NULL CHECK (namespace <> ''),
    name text NOT NULL CHECK (name <> ''),
    claim_uid text NOT NULL UNIQUE CHECK (claim_uid <> '')
);

-- +goose StatementBegin
CREATE FUNCTION notify_volume_change() RETURNS trigger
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

CREATE TRIGGER volume_change AFTER INSERT OR UPDATE OF environment_uid, deleting, retired ON environment_volume
    FOR EACH ROW EXECUTE FUNCTION notify_volume_change();
CREATE TRIGGER volume_claim_change AFTER INSERT ON environment_volume_kubernetes_claim
    FOR EACH ROW EXECUTE FUNCTION notify_volume_change();
