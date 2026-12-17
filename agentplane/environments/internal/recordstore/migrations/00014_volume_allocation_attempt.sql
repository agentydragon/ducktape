-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Keep a durable marker while the PVC create runs outside the database transaction. The stable
-- provision_id is the external idempotency token; revision fences replies from superseded attempts.
ALTER TABLE environment_volume
    ADD COLUMN allocation_revision bigint NOT NULL DEFAULT 0 CHECK (allocation_revision >= 0),
    ADD COLUMN allocation_started_at timestamptz,
    ADD COLUMN allocation_uncertain boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE environment_volume
    DROP COLUMN allocation_uncertain,
    DROP COLUMN allocation_started_at,
    DROP COLUMN allocation_revision;
