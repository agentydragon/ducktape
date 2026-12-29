-- +goose Up
-- An Environment binds its acting Identity by UID alone, so acting_identity_name is no longer written.
ALTER TABLE environment_record DROP CONSTRAINT environment_record_check;
