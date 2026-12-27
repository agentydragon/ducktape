-- +goose Up
-- All writers now select the UID-only conflict arbiter.
ALTER TABLE action_request DROP CONSTRAINT action_request_identity_idempotency_key;
