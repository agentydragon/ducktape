-- +goose Up
-- Keep the existing UID, name, revision, template/identity pins, ownership,
-- child-create fence, volume and assignment FKs on sandbox_record during rollout.
CREATE TABLE environment_spec (
    environment_uid uuid PRIMARY KEY REFERENCES sandbox_record(uid) ON DELETE CASCADE,
    created_at timestamptz,
    delete_requested_at timestamptz,
    spec_generation bigint NOT NULL,
    template_name text NOT NULL,
    preset text,
    claim_id text,
    desired_running boolean NOT NULL,
    wake_on_send boolean NOT NULL,
    allow_service_account_resume boolean NOT NULL,
    wake_generation bigint NOT NULL,
    idle_suspend_after_ns bigint,
    scope_runtime_state boolean NOT NULL,
    bootstrap_utf8 bytea NOT NULL
);

CREATE TABLE environment_create_receipt (
    environment_uid uuid PRIMARY KEY REFERENCES sandbox_record(uid) ON DELETE CASCADE,
    creator_spiffe_id text NOT NULL,
    initial_identity_uid uuid NOT NULL,
    request_proto bytea NOT NULL
);

CREATE TABLE environment_inbox_tag (
    environment_uid uuid REFERENCES environment_spec ON DELETE CASCADE,
    tag bytea NOT NULL,
    PRIMARY KEY (environment_uid, tag)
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

CREATE TABLE environment_runner_credential (
    environment_uid uuid PRIMARY KEY REFERENCES environment_spec ON DELETE CASCADE,
    pod_uid text,
    last_vmi_uid text,
    is_vm boolean NOT NULL
);

CREATE TYPE firecracker_suspend_step AS ENUM
    ('Preparing','Checkpointing','Resuming','Released');

CREATE TABLE environment_firecracker_suspend (
    environment_uid uuid PRIMARY KEY REFERENCES environment_spec ON DELETE CASCADE,
    generation bigint NOT NULL,
    idle_since timestamptz NOT NULL,
    step firecracker_suspend_step NOT NULL
);

CREATE TABLE environment_idle_blocker (
    environment_uid uuid NOT NULL REFERENCES environment_spec ON DELETE CASCADE,
    reason text NOT NULL,
    session_id text,
    UNIQUE NULLS NOT DISTINCT (environment_uid, reason, session_id)
);

CREATE TABLE environment_owned_claim (
    environment_uid uuid REFERENCES environment_spec ON DELETE CASCADE,
    purpose text CHECK (purpose IN ('State','Workspace')),
    claim_name text NOT NULL,
    claim_uid text NOT NULL,
    layout text NOT NULL,
    filesystem text NOT NULL,
    PRIMARY KEY (environment_uid, purpose)
);

-- A legacy writer updates only object. Drop the dependent projection in that
-- transaction; a new writer replaces it before commit. The create receipt is
-- immutable and independent of later spec/status writes.
-- +goose StatementBegin
CREATE FUNCTION invalidate_environment_spec() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM environment_spec WHERE environment_uid = OLD.uid;
    IF OLD.uid <> NEW.uid THEN
        DELETE FROM environment_create_receipt WHERE environment_uid = OLD.uid;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER invalidate_environment_spec BEFORE UPDATE OF object, uid ON sandbox_record
FOR EACH ROW EXECUTE FUNCTION invalidate_environment_spec();

-- +goose Down
DROP TRIGGER invalidate_environment_spec ON sandbox_record;
DROP FUNCTION invalidate_environment_spec();
DROP TABLE environment_owned_claim, environment_idle_blocker, environment_firecracker_suspend,
    environment_runner_credential, environment_lifecycle, environment_inbox_tag,
    environment_create_receipt, environment_spec;
DROP TYPE firecracker_suspend_step;
