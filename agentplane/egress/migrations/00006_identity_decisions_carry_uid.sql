-- +goose Up
-- Every writer records an Identity decision with its UID, and decisions are kept 7 days. NOT VALID trusts that
-- instead of scanning the table under an exclusive lock. PostgreSQL named the old, unnamed constraint.
ALTER TABLE egress_decision
    DROP CONSTRAINT egress_decision_check,
    ADD CONSTRAINT egress_decision_subject_identity_uid
        CHECK ((subject_identity IS NULL) = (subject_identity_uid IS NULL) AND subject_identity_uid <> '') NOT VALID;
