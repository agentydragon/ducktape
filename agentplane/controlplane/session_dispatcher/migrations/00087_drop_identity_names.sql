-- +goose Up
-- No Dispatcher image reads or writes the stored Identity names; Identities are recorded by UID.
ALTER TABLE session_record DROP COLUMN execution_identity_name, DROP COLUMN creator_identity_name,
    DROP COLUMN delegated_identity_name;
ALTER TABLE dispatch_record DROP COLUMN actor_identity_name, DROP COLUMN delegated_identity_name;
