-- +goose Up
-- A table per policy record kind, to replace policy_object. Writers keep both shapes current; a later migration
-- copies policy_object over, then adds unique names and the foreign keys to identity and policy_set. Until then a
-- replica that writes only policy_object leaves stale rows here, and a key would make those block its writes.

CREATE TABLE policy_set (
    uid uuid PRIMARY KEY,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 253),
    revision bigint NOT NULL CHECK (revision >= 1),
    generation bigint NOT NULL CHECK (generation >= 1),
    -- An agentplane.policy.resource.v1.PolicySetSpec.
    spec bytea NOT NULL
);

CREATE TABLE egress_credential (
    uid uuid PRIMARY KEY,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 253),
    revision bigint NOT NULL CHECK (revision >= 1),
    generation bigint NOT NULL CHECK (generation >= 1),
    -- An agentplane.policy.v1.EgressCredentialSpec.
    spec bytea NOT NULL
);

CREATE TABLE policy_binding (
    uid uuid PRIMARY KEY,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 253),
    revision bigint NOT NULL CHECK (revision >= 1),
    generation bigint NOT NULL CHECK (generation >= 1),
    -- The subject: one Identity, or every Identity. The flag keeps a missing subject from reading as every Identity.
    identity_uid uuid,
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
    set_uid uuid NOT NULL,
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
