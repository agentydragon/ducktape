-- +goose Up
-- Both controller versions must contend on the same reservation during rollout.
ALTER TABLE sandbox_child_create RENAME TO environment_child_create;
ALTER TABLE environment_child_create RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE environment_child_create RENAME CONSTRAINT sandbox_child_create_pkey TO environment_child_create_pkey;
ALTER TABLE environment_child_create RENAME CONSTRAINT sandbox_child_create_attempt_key TO environment_child_create_attempt_key;
ALTER TABLE environment_child_create RENAME CONSTRAINT sandbox_child_create_sandbox_uid_fkey TO environment_child_create_environment_uid_fkey;

-- Remove after the last controller using the old name has drained.
CREATE VIEW sandbox_child_create AS
SELECT environment_uid AS sandbox_uid, attempt, kind, name, started_at
FROM environment_child_create;

-- +goose Down
DROP VIEW sandbox_child_create;
ALTER TABLE environment_child_create RENAME CONSTRAINT environment_child_create_environment_uid_fkey TO sandbox_child_create_sandbox_uid_fkey;
ALTER TABLE environment_child_create RENAME CONSTRAINT environment_child_create_attempt_key TO sandbox_child_create_attempt_key;
ALTER TABLE environment_child_create RENAME CONSTRAINT environment_child_create_pkey TO sandbox_child_create_pkey;
ALTER TABLE environment_child_create RENAME COLUMN environment_uid TO sandbox_uid;
ALTER TABLE environment_child_create RENAME TO sandbox_child_create;
