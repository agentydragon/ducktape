-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Live registrations must be pinned to one Identity incarnation. Revoked history can retain its
-- previous NULL pin; it no longer authenticates and must not be rewritten or discarded.
ALTER TABLE workload_registration
    ADD CONSTRAINT workload_registration_live_subject_uid_required
    CHECK (revoked OR subject_identity_uid IS NOT NULL) NOT VALID;
ALTER TABLE workload_registration
    VALIDATE CONSTRAINT workload_registration_live_subject_uid_required;

-- +goose Down
ALTER TABLE workload_registration
    DROP CONSTRAINT workload_registration_live_subject_uid_required;
