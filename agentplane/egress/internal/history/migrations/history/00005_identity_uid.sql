-- +goose Up
-- Earlier names cannot be matched reliably to an incarnation. Preserve those rows
-- and allow replicas still writing the previous column set during rollout.
ALTER TABLE egress_decision ADD COLUMN subject_identity_uid text
    CHECK (subject_identity_uid IS NULL OR (subject_identity IS NOT NULL AND subject_identity_uid <> ''));
