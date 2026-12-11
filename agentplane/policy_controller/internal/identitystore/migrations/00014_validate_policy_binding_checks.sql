-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE policy_object
    VALIDATE CONSTRAINT policy_binding_egress_ready_retired,
    VALIDATE CONSTRAINT policy_binding_actions_ready_retired;

-- +goose Down
-- The checks already reject new rows before validation. Leave them validated
-- until the preceding migration restores the compatibility projection.
SELECT 1;
