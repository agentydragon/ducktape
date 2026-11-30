-- +goose Up
-- The Policy Controller's Identity record. Unused until `identity_store: database` (plans/identity_ownership.md).

-- One counter row: every transaction that changes the record set increments it in that transaction, so it follows
-- commit order (a sequence would not).
CREATE TABLE identity_revision (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL CHECK (revision >= 0)
);
INSERT INTO identity_revision (singleton, revision) VALUES (true, 0);

-- A deleted Identity stays as a tombstone (deleted_at set) so revisions stay comparable across restarts.
CREATE TABLE identity (
    uid uuid PRIMARY KEY,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 253),
    description text NOT NULL,
    -- The owner key of a declaring provider; NULL when the record is not declared.
    declaration text CHECK (declaration IS NULL OR declaration <> ''),
    idempotency_key text UNIQUE CHECK (idempotency_key IS NULL OR char_length(idempotency_key) BETWEEN 1 AND 200),
    -- Digest of the rest of the keyed request; set exactly when idempotency_key is.
    request_digest text,
    -- The revision of this row's last change.
    revision bigint NOT NULL CHECK (revision >= 1),
    created_at timestamptz NOT NULL,
    deleted_at timestamptz,
    CHECK ((idempotency_key IS NULL) = (request_digest IS NULL))
);
-- A name has at most one live incarnation.
CREATE UNIQUE INDEX identity_live_name ON identity (name) WHERE deleted_at IS NULL;
CREATE INDEX identity_revision_order ON identity (revision);

-- An owner's hold on one Identity incarnation; any claim blocks DeleteIdentity.
CREATE TABLE identity_claim (
    identity_uid uuid NOT NULL REFERENCES identity (uid),
    owner_kind text NOT NULL CHECK (owner_kind IN ('sandbox', 'session', 'connection')),
    claim_key text NOT NULL CHECK (claim_key <> ''),
    registered_at timestamptz NOT NULL,
    PRIMARY KEY (identity_uid, owner_kind, claim_key)
);
