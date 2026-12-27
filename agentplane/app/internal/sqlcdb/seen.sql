-- name: AdvanceThreadSeen :exec
INSERT INTO authored_thread_seen (operator_issuer, operator_subject, thread_id, seen_change)
VALUES ($1, $2, $3, $4)
ON CONFLICT (operator_issuer, operator_subject, thread_id) DO UPDATE
SET seen_change = EXCLUDED.seen_change
WHERE authored_thread_seen.seen_change < EXCLUDED.seen_change;

-- name: ThreadSeen :many
SELECT thread_id, seen_change FROM authored_thread_seen
WHERE operator_issuer = $1 AND operator_subject = $2 AND thread_id = ANY($3::uuid[]);
