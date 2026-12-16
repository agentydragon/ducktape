-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Do not reclaim Identities for historical deletions. The placement writer
-- opts in only while detaching a Session whose Identity is still claimed.
ALTER TABLE session ADD COLUMN retain_detached_input boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT retained_input_requires_deletion
    CHECK (NOT retain_detached_input OR environment_deleted_at IS NOT NULL);
