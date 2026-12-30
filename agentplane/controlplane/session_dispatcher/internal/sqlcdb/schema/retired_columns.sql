-- CLEANUP(added 2026-12-30): Delete this file in the change whose migration drops these columns, once
--   staging runs a control-plane image built with it.
-- For code generation only: the Dispatcher no longer reads or writes the mailbox sender names, so no
-- generated query may select them. sqlc expands `SELECT *` from mailbox_item into its columns.
DROP VIEW mailbox_item;
ALTER TABLE mailbox_delivery DROP COLUMN sender_identity_name, DROP COLUMN sender_environment_name;
CREATE VIEW mailbox_item AS
SELECT d.session_id, d.cursor, d.kind, d.created_at, d.provider, d.source_event_key, d.subscription_ids, c.payload,
    d.message_id, d.sender_identity_uid, d.idempotency_key, c.body, d.from_session, d.sender_environment_uid
FROM mailbox_delivery d JOIN mailbox_content c USING (content_id);
