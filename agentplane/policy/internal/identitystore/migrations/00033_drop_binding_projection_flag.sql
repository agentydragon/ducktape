-- +goose Up
-- Deploy after all Policy Controller replicas use the Goose 32 queries.
ALTER TABLE policy_object DROP COLUMN binding_projection_supplied;
