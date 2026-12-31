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
        RAISE EXCEPTION 'policy_controller v54 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

-- Identities. Deleted ones stay, so a name can be reused but a UID never is.

CREATE TABLE identity (
    uid uuid PRIMARY KEY,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 253),
    description text NOT NULL,
    idempotency_key text UNIQUE CHECK (char_length(idempotency_key) BETWEEN 1 AND 200),
    request_digest text,
    revision bigint NOT NULL CHECK (revision >= 1),
    created_at timestamptz NOT NULL,
    deleted_at timestamptz,
    CHECK ((idempotency_key IS NULL) = (request_digest IS NULL))
);

CREATE UNIQUE INDEX identity_live_name ON identity (name) WHERE deleted_at IS NULL;
CREATE INDEX identity_revision_order ON identity (revision);

CREATE TABLE identity_revision (
    singleton boolean DEFAULT true PRIMARY KEY CHECK (singleton),
    revision bigint NOT NULL CHECK (revision >= 0)
);

INSERT INTO identity_revision (revision) VALUES (0);

CREATE TABLE identity_claim (
    identity_uid uuid REFERENCES identity,
    owner_kind text CHECK (owner_kind IN ('environment', 'session', 'connection')),
    claim_key text CHECK (claim_key <> ''),
    registered_at timestamptz NOT NULL,
    PRIMARY KEY (identity_uid, owner_kind, claim_key)
);

-- Policy records

-- The former shape of every policy record, no longer read or written. A later migration drops it.
CREATE TABLE policy_object (
    kind text CHECK (kind IN (
        'PolicyBinding', 'PolicySet', 'ManagedServiceAccount', 'ServiceAccountGrant', 'KubernetesRoleSet',
        'EgressCredential'
    )),
    name text,
    uid uuid NOT NULL UNIQUE,
    revision bigint NOT NULL,
    identity_uid uuid REFERENCES identity,
    identity_owned boolean DEFAULT false NOT NULL,
    binding_expires_at timestamptz,
    record bytea NOT NULL,
    PRIMARY KEY (kind, name),
    CHECK (identity_uid IS NULL OR kind = 'PolicyBinding'),
    CHECK (NOT identity_owned OR identity_uid IS NOT NULL),
    CONSTRAINT policy_object_no_managed_accounts CHECK (kind <> 'ManagedServiceAccount')
);

CREATE INDEX policy_object_identity ON policy_object (identity_uid) WHERE identity_uid IS NOT NULL;

CREATE TABLE policy_revision (
    singleton boolean DEFAULT true PRIMARY KEY CHECK (singleton),
    revision bigint NOT NULL CHECK (revision >= 0)
);

INSERT INTO policy_revision (revision) VALUES (0);

CREATE TABLE policy_set (
    uid uuid PRIMARY KEY,
    name text NOT NULL UNIQUE CHECK (char_length(name) BETWEEN 1 AND 253),
    revision bigint NOT NULL CHECK (revision >= 1),
    generation bigint NOT NULL CHECK (generation >= 1),
    -- An agentplane.policy.resource.v1.PolicySetSpec.
    spec bytea NOT NULL
);

CREATE TABLE egress_credential (
    uid uuid PRIMARY KEY,
    name text NOT NULL UNIQUE CHECK (char_length(name) BETWEEN 1 AND 253),
    revision bigint NOT NULL CHECK (revision >= 1),
    generation bigint NOT NULL CHECK (generation >= 1),
    -- An agentplane.policy.v1.EgressCredentialSpec.
    spec bytea NOT NULL
);

CREATE TABLE policy_binding (
    uid uuid PRIMARY KEY,
    name text NOT NULL UNIQUE CHECK (char_length(name) BETWEEN 1 AND 253),
    revision bigint NOT NULL CHECK (revision >= 1),
    generation bigint NOT NULL CHECK (generation >= 1),
    -- The subject: one Identity, or every Identity. The flag keeps a missing subject from reading as every Identity.
    identity_uid uuid REFERENCES identity,
    all_identities boolean NOT NULL,
    -- DeleteIdentity removes the binding with its subject.
    identity_owned boolean NOT NULL,
    expires_at timestamptz,
    -- The keyed GrantIdentityPolicyBinding request that created the binding.
    grant_idempotency_key text CHECK (char_length(grant_idempotency_key) BETWEEN 1 AND 200),
    grant_request_digest text CHECK (grant_request_digest <> ''),
    CHECK (all_identities = (identity_uid IS NULL)),
    CHECK (NOT identity_owned OR identity_uid IS NOT NULL),
    CHECK ((grant_idempotency_key IS NULL) = (grant_request_digest IS NULL))
);

CREATE INDEX policy_binding_identity ON policy_binding (identity_uid) WHERE identity_uid IS NOT NULL;

-- A binding's PolicySets in the order it names them, duplicates included.
CREATE TABLE policy_binding_set (
    binding_uid uuid REFERENCES policy_binding ON DELETE CASCADE,
    position integer CHECK (position >= 0),
    set_uid uuid NOT NULL REFERENCES policy_set,
    PRIMARY KEY (binding_uid, position)
);

CREATE INDEX policy_binding_set_set ON policy_binding_set (set_uid);

-- What each reader reported about a binding, one row per condition type. Reason and message are a reader's UTF-8
-- text, which may hold NUL, so they are bytea.
CREATE TABLE policy_binding_condition (
    binding_uid uuid REFERENCES policy_binding ON DELETE CASCADE,
    type text CHECK (type <> ''),
    status text NOT NULL CHECK (status IN ('True', 'False', 'Unknown')),
    reason bytea NOT NULL CHECK (reason <> ''),
    message bytea NOT NULL,
    observed_generation bigint NOT NULL,
    last_transition_time timestamptz NOT NULL,
    PRIMARY KEY (binding_uid, type)
);

-- Idempotency keys of policy record creations.
CREATE TABLE policy_create_key (
    kind text CHECK (kind IN (
        'PolicyBinding', 'PolicySet', 'ManagedServiceAccount', 'ServiceAccountGrant', 'KubernetesRoleSet',
        'EgressCredential'
    )),
    name text,
    caller text,
    key text CHECK (char_length(key) BETWEEN 1 AND 200),
    digest text NOT NULL,
    record_uid uuid NOT NULL,
    PRIMARY KEY (kind, name, caller, key)
);

-- Workload registrations

CREATE TABLE workload_registration (
    namespace text NOT NULL CHECK (namespace <> ''),
    name text NOT NULL CHECK (name <> ''),
    uid uuid PRIMARY KEY,
    revision bigint DEFAULT 1 NOT NULL CHECK (revision > 0),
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
    CONSTRAINT workload_registration_subject_name_required CHECK (subject_identity_name <> ''),
    CONSTRAINT workload_registration_live_subject_uid_required CHECK (revoked OR subject_identity_uid IS NOT NULL),
    CONSTRAINT workload_registration_generation CHECK (revoked OR generation > 0),
    CONSTRAINT workload_registration_one_holder CHECK (
        revoked OR num_nonnulls(environment_uid, action_box_identity_uid, standing_declaration_uid) = 1
    ),
    CONSTRAINT workload_registration_environment CHECK (
        (environment_name IS NULL) = (environment_uid IS NULL)
        AND environment_name <> '' AND environment_uid <> ''
    ),
    CONSTRAINT workload_registration_action_box CHECK (
        (action_box_identity_name IS NULL) = (action_box_identity_uid IS NULL)
        AND action_box_identity_name <> '' AND action_box_identity_uid <> ''
    ),
    CONSTRAINT workload_registration_standing CHECK (standing_declaration_uid <> ''),
    CONSTRAINT workload_registration_pod CHECK (
        (pod_name IS NULL) = (pod_uid IS NULL) AND pod_name <> '' AND pod_uid <> '' AND vmi_uid <> ''
    ),
    CONSTRAINT workload_registration_report CHECK (
        observed_generation > 0 AND credential_id <> '' AND secret_name <> ''
        AND accepted_pod_uid <> '' AND accepted_vmi_uid <> ''
        AND num_nonnulls(accepted_pod_uid, accepted_vmi_uid) <= 1
        AND (ready IS NULL) = (ready_reason IS NULL) AND (ready IS NULL) = (ready_message IS NULL)
        AND ready_reason <> ''
    )
);

CREATE UNIQUE INDEX workload_registration_live_name ON workload_registration (namespace, name) WHERE NOT revoked;
CREATE INDEX workload_registration_live_typed_subject
    ON workload_registration (subject_identity_name, subject_identity_uid) WHERE NOT revoked;

CREATE TABLE workload_registration_issued_uri (
    uri text PRIMARY KEY,
    registration_uid uuid NOT NULL REFERENCES workload_registration
);

-- Leases that let one replica at a time run a job.
CREATE TABLE singleton_lease (
    name text PRIMARY KEY CHECK (name <> ''),
    holder uuid NOT NULL,
    expires_at timestamptz NOT NULL
);
