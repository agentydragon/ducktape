-- +goose Up
-- Deploy after every Policy Controller replica runs Goose 34: older replicas read the object JSON and
-- the authority epoch.
DROP TRIGGER workload_registration_legacy_object ON workload_registration;
DROP FUNCTION workload_registration_legacy_object();
ALTER TABLE workload_registration DROP COLUMN object;
DROP TABLE workload_registration_authority;
