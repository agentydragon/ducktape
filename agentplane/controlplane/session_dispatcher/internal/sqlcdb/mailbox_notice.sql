-- The deletion fence refuses a notice to a deleted environment, so its entries stay unannounced.
-- name: MailboxesWithUnannouncedEntries :many
WITH pending AS (
    SELECT m.session_id, e.batchable, min(e.created_at)::timestamptz AS oldest, max(e.created_at)::timestamptz AS newest
    FROM session_mailbox m
    JOIN mailbox_delivery e ON e.session_id = m.session_id AND e.cursor > greatest(m.covered, m.acknowledged)
    JOIN session_record s ON s.session_id = m.session_id AND s.closed_at IS NULL AND s.environment_deleted_at IS NULL
    GROUP BY m.session_id, e.batchable
)
-- Limit mailboxes, not classes: the newest class may have the earliest deadline.
SELECT p.session_id, p.batchable, p.oldest, p.newest FROM pending p
WHERE p.session_id IN (SELECT session_id FROM pending GROUP BY session_id ORDER BY min(oldest) LIMIT 1000);

-- name: SessionPlacement :one
SELECT COALESCE(environment_uid::text, '')::text AS environment_uid FROM session_record WHERE session_id = $1;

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
-- name: UnannouncedEntryTimes :many
SELECT batchable, min(created_at)::timestamptz AS oldest, max(created_at)::timestamptz AS newest FROM mailbox_delivery
WHERE session_id = $1 AND cursor > $2 GROUP BY batchable;
