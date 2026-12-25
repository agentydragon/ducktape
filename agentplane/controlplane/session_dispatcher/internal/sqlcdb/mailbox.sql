-- name: SessionClosedForCaller :one
SELECT (session.closed_at IS NOT NULL)::bool AS closed FROM session
WHERE session.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR (session.execution_identity_name, session.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])));

-- name: LockSessionMailbox :one
SELECT mailbox_id, last_cursor, acknowledged, covered, notice_command_id FROM session_mailbox WHERE session_id = $1 FOR UPDATE;

-- A Session predating mailboxes has no mailbox row: mailbox_id is NULL.
-- name: GetMailboxForCaller :one
SELECT m.mailbox_id, COALESCE(m.last_cursor, 0)::bigint AS last_cursor, COALESCE(m.acknowledged, 0)::bigint AS acknowledged,
    COALESCE(m.covered, 0)::bigint AS covered, (s.closed_at IS NOT NULL)::bool AS closed
FROM session s LEFT JOIN session_mailbox m ON m.session_id = s.session_id
WHERE s.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR (s.execution_identity_name, s.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])));

-- name: MailboxEntriesAfter :many
SELECT * FROM mailbox_entry WHERE session_id = sqlc.arg(session_id) AND cursor > sqlc.arg(after)
ORDER BY cursor LIMIT sqlc.arg(row_limit);

-- name: GetMailboxEntry :one
SELECT * FROM mailbox_entry WHERE session_id = $1 AND cursor = $2;

-- name: AcknowledgeMailbox :exec
UPDATE session_mailbox SET acknowledged = $2 WHERE session_id = $1;

-- name: SetMailboxLastCursor :exec
UPDATE session_mailbox SET last_cursor = $2 WHERE session_id = $1;

-- name: MailboxEventByKey :one
SELECT * FROM mailbox_entry
WHERE session_id = sqlc.arg(session_id) AND kind = sqlc.arg(kind) AND provider = sqlc.arg(provider)::text AND source_event_key = sqlc.arg(source_event_key)::text;

-- A rule on mailbox_entry rewrites this onto mailbox_delivery.
-- name: SetMailboxEntrySubscriptions :exec
UPDATE mailbox_entry SET subscription_ids = sqlc.arg(subscription_ids)::text[]
WHERE session_id = sqlc.arg(session_id) AND cursor = sqlc.arg(cursor);

-- name: InsertMailboxEvent :exec
INSERT INTO mailbox_entry (session_id, cursor, kind, provider, source_event_key, subscription_ids, payload)
VALUES (sqlc.arg(session_id), sqlc.arg(cursor), sqlc.arg(kind), sqlc.arg(provider)::text, sqlc.arg(source_event_key)::text,
    sqlc.arg(subscription_ids)::text[], sqlc.arg(payload)::bytea);

-- name: MailboxMessageByKey :one
SELECT * FROM mailbox_entry
WHERE session_id = sqlc.arg(session_id) AND kind = sqlc.arg(kind) AND sender_identity_name = sqlc.arg(sender_identity_name)::text
    AND sender_identity_uid = sqlc.arg(sender_identity_uid)::text AND idempotency_key = sqlc.arg(idempotency_key)::text;

-- name: CountPendingSenderMessages :one
SELECT count(*) FROM mailbox_entry
WHERE session_id = sqlc.arg(session_id) AND kind = sqlc.arg(kind) AND cursor > sqlc.arg(acknowledged)
    AND sender_identity_name = sqlc.arg(sender_identity_name)::text AND sender_identity_uid = sqlc.arg(sender_identity_uid)::text;

-- name: InsertMailboxMessage :exec
INSERT INTO mailbox_entry (session_id, cursor, kind, message_id, sender_identity_name, sender_identity_uid,
    sender_sandbox, idempotency_key, body, from_session, sender_sandbox_uid)
VALUES (sqlc.arg(session_id), sqlc.arg(cursor), sqlc.arg(kind), sqlc.arg(message_id)::uuid, sqlc.arg(sender_identity_name)::text,
    sqlc.arg(sender_identity_uid)::text, sqlc.arg(sender_sandbox)::text, sqlc.arg(idempotency_key)::text, sqlc.arg(body)::text,
    sqlc.narg(from_session), NULLIF(sqlc.arg(sender_sandbox_uid)::text, ''));

-- name: GetSentMailboxMessage :one
SELECT e.session_id, e.idempotency_key, e.created_at, (e.cursor <= m.covered)::bool AS covered,
    (e.cursor <= m.acknowledged)::bool AS acknowledged
FROM mailbox_entry e JOIN session_mailbox m ON m.session_id = e.session_id
WHERE e.kind = sqlc.arg(kind) AND e.message_id = sqlc.arg(message_id)::uuid;

-- name: GetSentMailboxMessageFromSender :one
SELECT e.session_id, e.idempotency_key, e.created_at, (e.cursor <= m.covered)::bool AS covered,
    (e.cursor <= m.acknowledged)::bool AS acknowledged
FROM mailbox_entry e JOIN session_mailbox m ON m.session_id = e.session_id
WHERE e.kind = sqlc.arg(kind) AND e.message_id = sqlc.arg(message_id)::uuid
    AND e.sender_identity_name = sqlc.arg(sender_identity_name) AND e.sender_identity_uid = sqlc.arg(sender_identity_uid);
