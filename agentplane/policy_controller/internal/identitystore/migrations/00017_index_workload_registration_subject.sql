-- +goose NO TRANSACTION
-- +goose Up
-- A cancelled concurrent build can leave an invalid index without a Goose marker.
DROP INDEX CONCURRENTLY IF EXISTS workload_registration_live_typed_subject;
CREATE INDEX CONCURRENTLY workload_registration_live_typed_subject
    ON workload_registration (subject_identity_name, subject_identity_uid) WHERE NOT revoked;
