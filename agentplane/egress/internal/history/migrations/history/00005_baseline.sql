-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
    version bigint := (SELECT max(version_id) FROM egress_goose_version WHERE is_applied);
BEGIN
    IF version = 0 THEN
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
    ELSIF version <> 4 OR to_regclass('egress_decision_identity_recent') IS NULL THEN
        RAISE EXCEPTION 'expected an empty database or Egress v4 with its identity index, found version %', version;
    END IF;
END;
$$;
-- +goose StatementEnd

-- Earlier names cannot be matched reliably to an incarnation. Preserve those rows
-- and allow replicas still writing the previous column set during rollout.
ALTER TABLE egress_decision ADD COLUMN subject_identity_uid text
    CHECK (subject_identity_uid IS NULL OR (subject_identity IS NOT NULL AND subject_identity_uid <> ''));
