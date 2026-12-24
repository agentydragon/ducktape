-- +goose Up
-- Every grant names the Identity chosen at consent. Staging held no grant without one on 2026-12-24.
ALTER TABLE external_connection_grant
    ALTER COLUMN original_identity_name SET NOT NULL,
    ALTER COLUMN original_identity_uid SET NOT NULL;
