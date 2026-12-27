-- +goose Up
-- PostgreSQL checks existing keys as it builds the constraint. If two
-- retained requests would become ambiguous, fail without deleting either.
-- Keep the name-based arbiter until every old ON CONFLICT writer has drained.
ALTER TABLE action_request ADD CONSTRAINT action_request_uid_idempotency_key
    UNIQUE (caller_identity_uid, idempotency_key);

-- A verified Identity may have no display label.
ALTER TABLE action_request DROP CONSTRAINT action_request_one_caller,
    ADD CONSTRAINT action_request_one_caller CHECK (
        (caller_namespace IS NOT NULL AND caller_name IS NOT NULL AND caller_identity_name IS NULL AND caller_identity_uid IS NULL)
        OR (caller_namespace IS NULL AND caller_name IS NULL AND caller_uid IS NULL
            AND caller_identity_uid IS NOT NULL AND caller_identity_uid <> '')
    );
