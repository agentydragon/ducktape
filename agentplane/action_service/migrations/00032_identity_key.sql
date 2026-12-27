-- +goose Up
-- PostgreSQL checks existing keys as it builds the constraint. If two
-- retained requests would become ambiguous, fail without deleting either.
-- Keep the name-based arbiter until every old ON CONFLICT writer has drained.
ALTER TABLE action_request ADD CONSTRAINT action_request_uid_idempotency_key
    UNIQUE (caller_identity_uid, idempotency_key);
