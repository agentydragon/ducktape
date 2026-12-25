-- Environments owns these tables and their migrations
-- (//agentplane/controlplane/environments/internal/recordstore:sql). They share the Dispatcher's
-- database under the environment_records schema. This file declares only the columns the
-- Dispatcher reads, so sqlc can check those queries.
CREATE SCHEMA environment_records;
CREATE TABLE environment_records.sandbox_record (uid uuid PRIMARY KEY);
CREATE TABLE environment_records.environment_spec (
    environment_uid uuid PRIMARY KEY,
    delete_requested_at timestamptz
);
CREATE TABLE environment_records.environment_volume (
    uid uuid PRIMARY KEY,
    deleting boolean NOT NULL,
    retired boolean NOT NULL,
    purpose text NOT NULL
);
