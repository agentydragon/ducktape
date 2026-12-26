-- +goose Up
-- Writers store only `record`; Policy Controllers from #27353 on read nothing else. Deploy after
-- every replica runs one: older replicas read `object`. Replicas still on #27353 write `object` during
-- the roll, so a later migration drops the column.
ALTER TABLE policy_object DROP CONSTRAINT policy_binding_pins;
DROP TRIGGER service_account_grant_pins ON policy_object;
DROP FUNCTION check_role_pins(), policy_binding_pinned(json, uuid), policy_pin_spec(json),
    policy_uid_list(json), policy_uid_ref(json);
ALTER TABLE policy_object ALTER COLUMN object DROP NOT NULL, ALTER COLUMN record SET NOT NULL;
