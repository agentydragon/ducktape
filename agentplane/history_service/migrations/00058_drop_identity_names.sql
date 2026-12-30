-- +goose Up
-- History reads and writes Identities by UID, and no ServiceAccount writer remains.
DROP INDEX ix_history_execution_principal_recorded;
ALTER TABLE session_history
    DROP CONSTRAINT history_writer_complete,
    DROP CONSTRAINT history_execution_principal_complete,
    DROP CONSTRAINT history_writer_one_kind,
    DROP COLUMN writer_namespace,
    DROP COLUMN writer_name,
    DROP COLUMN writer_uid,
    DROP COLUMN writer_identity_name,
    DROP COLUMN execution_principal_namespace,
    DROP COLUMN execution_principal_name,
    DROP COLUMN execution_principal_uid,
    DROP COLUMN execution_identity_name,
    ADD CONSTRAINT history_writer_one_kind CHECK (num_nonnulls(writer_identity_uid, writer_service_uri) <= 1);
