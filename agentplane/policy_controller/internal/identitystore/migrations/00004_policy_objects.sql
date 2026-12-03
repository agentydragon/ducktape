-- +goose Up
CREATE TABLE policy_revision (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL CHECK (revision >= 0)
);
INSERT INTO policy_revision (revision) VALUES (0);

CREATE TABLE policy_object (
    kind text NOT NULL CHECK (kind IN ('PolicyBinding', 'PolicySet')),
    name text NOT NULL,
    uid uuid NOT NULL UNIQUE,
    revision bigint NOT NULL,
    object jsonb NOT NULL,
    identity_uid uuid REFERENCES identity (uid),
    identity_owned boolean NOT NULL DEFAULT false,
    PRIMARY KEY (kind, name),
    CHECK (identity_uid IS NULL OR kind = 'PolicyBinding'),
    CHECK (NOT identity_owned OR identity_uid IS NOT NULL)
);
CREATE INDEX policy_object_identity ON policy_object (identity_uid) WHERE identity_uid IS NOT NULL;

-- Keep a successful create's key after deletion so that retries cannot claim a replacement.
CREATE TABLE policy_create_key (
    kind text NOT NULL CHECK (kind IN ('PolicyBinding', 'PolicySet')),
    name text NOT NULL,
    caller text NOT NULL,
    key text NOT NULL CHECK (char_length(key) BETWEEN 1 AND 200),
    digest text NOT NULL,
    record_uid uuid NOT NULL,
    PRIMARY KEY (kind, name, caller, key)
);
