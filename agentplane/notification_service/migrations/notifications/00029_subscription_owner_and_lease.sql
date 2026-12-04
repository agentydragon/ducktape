-- +goose Up
-- +goose StatementBegin
-- A subscription carries its own owner and source lease, so source work is fenced on the subscription and the
-- Session's inbox row no longer serializes anything. The inbox tables stay until NOTIFICATION_INBOX_TABLES_DROP
-- removes them in a later release; no code reads or writes them after this migration.
--
-- Roll-safety: the previous image creates subscriptions without owner columns and leases the inbox row. This
-- migration therefore needs every replica replaced before a Session subscribes, which the cutover guarantees:
-- Sessions are stopped and every subscription was deleted by 00028.
ALTER TABLE subscription ADD COLUMN owner_identity_name varchar;
ALTER TABLE subscription ADD COLUMN owner_identity_uid varchar;
ALTER TABLE subscription ADD COLUMN claim uuid;
ALTER TABLE subscription ADD COLUMN claim_until timestamp with time zone;

UPDATE subscription s SET owner_identity_name = i.owner_identity_name, owner_identity_uid = i.owner_identity_uid
FROM inbox i WHERE i.session_id = s.session_id;

ALTER TABLE subscription ALTER COLUMN owner_identity_name SET NOT NULL;
ALTER TABLE subscription ALTER COLUMN owner_identity_uid SET NOT NULL;
ALTER TABLE subscription ADD CONSTRAINT subscription_owner_identity_present
    CHECK (owner_identity_name <> '' AND owner_identity_uid <> '');
ALTER TABLE subscription DROP CONSTRAINT subscription_session_id_fkey;

CREATE INDEX subscription_session_owner_idx ON subscription (owner_identity_name, owner_identity_uid, session_id);
-- +goose StatementEnd
