-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Fail the cutover if any account still needs the old worker to revoke its
-- credential or remove native resources. Keep historical create keys.
ALTER TABLE policy_object
    ADD CONSTRAINT policy_object_no_managed_accounts
    CHECK (kind <> 'ManagedServiceAccount') NOT VALID;
ALTER TABLE policy_object VALIDATE CONSTRAINT policy_object_no_managed_accounts;

-- +goose Down
ALTER TABLE policy_object DROP CONSTRAINT policy_object_no_managed_accounts;
