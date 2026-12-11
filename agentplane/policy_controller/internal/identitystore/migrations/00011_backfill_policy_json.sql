-- +goose Up
UPDATE policy_object SET object_json = object::json,
    binding_expires_at = CASE WHEN kind = 'PolicyBinding' THEN (object #>> '{spec,expiresAt}')::timestamptz END
WHERE object_json IS NULL;

ALTER TABLE policy_object ADD CONSTRAINT policy_object_json_not_null CHECK (object_json IS NOT NULL) NOT VALID;
ALTER TABLE policy_object VALIDATE CONSTRAINT policy_object_json_not_null;

-- +goose Down
ALTER TABLE policy_object DROP CONSTRAINT policy_object_json_not_null;
