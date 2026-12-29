-- The deletion fence refuses a notice to a deleted environment, so its entries stay unannounced.
-- name: MailboxesWithUnannouncedEntries :many
SELECT m.session_id, min(e.created_at)::timestamptz AS oldest, max(e.created_at)::timestamptz AS newest
FROM session_mailbox m
JOIN mailbox_item e ON e.session_id = m.session_id AND e.cursor > greatest(m.covered, m.acknowledged)
JOIN session_record s ON s.session_id = m.session_id AND s.closed_at IS NULL AND s.environment_deleted_at IS NULL
GROUP BY m.session_id ORDER BY min(e.created_at) LIMIT 1000;

-- name: SessionPlacement :one
SELECT environment_name, environment_uid::text AS environment_uid FROM session_record WHERE session_id = $1;

-- name: SessionClosed :one
SELECT (closed_at IS NOT NULL)::bool AS closed FROM session_record WHERE session_id = $1;

-- name: DispatchState :one
SELECT state_value FROM dispatch_record WHERE command_id = $1;

-- name: RecordMailboxNotice :exec
UPDATE session_mailbox SET covered = sqlc.arg(through), notice_command_id = sqlc.arg(notice_command_id)::text, notice_through = sqlc.arg(through)
WHERE session_id = sqlc.arg(session_id);

-- name: LatestMailboxNotice :one
SELECT m.notice_command_id::text AS notice_command_id, m.notice_through::bigint AS notice_through, d.state_value, d.reason
FROM session_mailbox m LEFT JOIN dispatch_record d ON d.command_id = m.notice_command_id
WHERE m.session_id = $1 AND m.notice_command_id IS NOT NULL;

-- Callers read this only when entries exist beyond after.
-- name: UnannouncedEntryTimes :one
SELECT min(created_at)::timestamptz AS oldest, max(created_at)::timestamptz AS newest FROM mailbox_item
WHERE session_id = $1 AND cursor > $2;
