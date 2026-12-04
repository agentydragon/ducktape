-- +goose Up
-- Installing this schema does not copy Kubernetes data or select a new authority.
CREATE TABLE workload_registration_authority (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    epoch bigint NOT NULL CHECK (epoch > 0),
    phase text NOT NULL CHECK (phase IN ('kubernetes', 'postgres', 'frozen')),
    source_revision text NOT NULL DEFAULT ''
);
INSERT INTO workload_registration_authority (epoch, phase) VALUES (1, 'kubernetes');

CREATE TABLE workload_registration (
    namespace text NOT NULL CHECK (namespace <> ''),
    name text NOT NULL CHECK (name <> ''),
    uid uuid PRIMARY KEY,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    -- The legacy record's metadata/spec/status, with no Secret contents.
    object jsonb NOT NULL CHECK (jsonb_typeof(object) = 'object'),
    revoked boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX workload_registration_live_name ON workload_registration (namespace, name) WHERE NOT revoked;
CREATE INDEX workload_registration_live_subject ON workload_registration ((object #>> '{spec,subject,identity,name}')) WHERE NOT revoked;

-- Do not accept an issuer accidentally reusing a retired identifier. Uniqueness
-- is scoped to the exact URI because the verifier matches the full URI.
CREATE TABLE workload_registration_issued_uri (
    uri text PRIMARY KEY,
    registration_uid uuid NOT NULL REFERENCES workload_registration (uid)
);
