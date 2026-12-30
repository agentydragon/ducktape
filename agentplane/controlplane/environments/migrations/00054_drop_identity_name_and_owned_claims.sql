-- +goose Up
-- Environments bind their acting Identity by UID alone, and an Environment no longer owns claims of its own.
ALTER TABLE environment_record DROP COLUMN acting_identity_name;
DROP TABLE environment_owned_claim;
