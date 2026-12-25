-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM egress_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('egress_goose_version', 'egress_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'egress baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

CREATE TABLE egress_decision (
    event_id UUID PRIMARY KEY,
    decided_at TIMESTAMPTZ NOT NULL,
    ingested_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    producer_id UUID NOT NULL,
    subject_name TEXT,
    subject_namespace TEXT,
    source_pod_uid TEXT,
    connection_id TEXT NOT NULL,
    phase TEXT NOT NULL,
    method TEXT NOT NULL,
    host TEXT NOT NULL,
    port INTEGER NOT NULL,
    outcome TEXT NOT NULL,
    reason TEXT,
    binding TEXT,
    policy TEXT,
    rule INTEGER,
    substituted BOOLEAN NOT NULL,
    address INET,
    impersonated_namespace TEXT,
    impersonated_name TEXT,
    subject_identity TEXT,
    -- Decisions from older writers may have a name without an incarnation.
    subject_identity_uid TEXT
        CHECK (subject_identity_uid IS NULL OR (subject_identity IS NOT NULL AND subject_identity_uid <> '')),
    CONSTRAINT egress_decision_impersonated_whole CHECK ((impersonated_namespace IS NULL) = (impersonated_name IS NULL)),
    CONSTRAINT egress_decision_subject_one_kind CHECK (subject_identity IS NULL OR subject_namespace IS NULL),
    CONSTRAINT egress_decision_subject_whole CHECK ((subject_namespace IS NULL) = (subject_name IS NULL))
);
CREATE INDEX egress_decision_subject_recent
    ON egress_decision (subject_namespace, subject_name, decided_at, event_id);
CREATE INDEX egress_decision_denials_recent
    ON egress_decision (outcome, decided_at, event_id);
CREATE INDEX egress_decision_retention
    ON egress_decision (decided_at, event_id);
CREATE INDEX egress_decision_identity_recent
    ON egress_decision (subject_identity, decided_at, event_id) WHERE subject_identity IS NOT NULL;
