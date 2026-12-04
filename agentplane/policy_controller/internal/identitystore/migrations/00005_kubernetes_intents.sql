-- +goose Up
ALTER TABLE policy_object DROP CONSTRAINT policy_object_kind_check;
ALTER TABLE policy_object ADD CONSTRAINT policy_object_kind_check CHECK (
    kind IN ('PolicyBinding', 'PolicySet', 'ManagedServiceAccount', 'ServiceAccountGrant', 'KubernetesRoleSet')
);
ALTER TABLE policy_create_key DROP CONSTRAINT policy_create_key_kind_check;
ALTER TABLE policy_create_key ADD CONSTRAINT policy_create_key_kind_check CHECK (
    kind IN ('PolicyBinding', 'PolicySet', 'ManagedServiceAccount', 'ServiceAccountGrant', 'KubernetesRoleSet')
);

-- +goose Down
-- Do not silently discard intent, pending cleanup, or create receipts on downgrade.
ALTER TABLE policy_object DROP CONSTRAINT policy_object_kind_check;
ALTER TABLE policy_object ADD CONSTRAINT policy_object_kind_check CHECK (kind IN ('PolicyBinding', 'PolicySet'));
ALTER TABLE policy_create_key DROP CONSTRAINT policy_create_key_kind_check;
ALTER TABLE policy_create_key ADD CONSTRAINT policy_create_key_kind_check CHECK (kind IN ('PolicyBinding', 'PolicySet'));
