-- +goose Up
SET LOCAL lock_timeout = '5s';

-- The trigger fills all three projections, including for revoked rows.
UPDATE workload_registration SET object = object WHERE object_json IS NULL;
ALTER TABLE workload_registration
    VALIDATE CONSTRAINT workload_registration_subject_name_required,
    VALIDATE CONSTRAINT workload_registration_json_required;
