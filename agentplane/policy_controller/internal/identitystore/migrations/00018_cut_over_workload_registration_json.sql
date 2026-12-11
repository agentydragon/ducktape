-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Deploy the typed reader and writer before dropping the legacy document.
-- The mirror keeps the copies equal while waiting to take the DDL lock.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM workload_registration
        WHERE subject_identity_name IS DISTINCT FROM (object #>> '{spec,subject,identity,name}')
           OR subject_identity_uid::text IS DISTINCT FROM NULLIF(object #>> '{spec,subject,identity,uid}', '')
           OR object_json::text IS DISTINCT FROM object::text
    ) THEN
        RAISE EXCEPTION 'workload registration projections disagree; legacy column was not dropped';
    END IF;
END;
$$;
-- +goose StatementEnd

LOCK TABLE workload_registration IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER workload_registration_mirror_object ON workload_registration;
DROP FUNCTION workload_registration_mirror_object();

-- Dropping the legacy column also drops its expression index and type check.
ALTER TABLE workload_registration DROP COLUMN object;
ALTER TABLE workload_registration RENAME COLUMN object_json TO object;
ALTER TABLE workload_registration
    ALTER COLUMN object SET NOT NULL,
    ALTER COLUMN subject_identity_name SET NOT NULL;
