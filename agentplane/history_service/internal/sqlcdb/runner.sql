-- name: ClaimFold :many
SELECT pending.session_id, pending.version FROM session_fold_pending pending
            WHERE NOT EXISTS (SELECT 1 FROM session_projection_lease lease WHERE lease.session_id = pending.session_id
                AND lease.expires_at > clock_timestamp() AND lease.token <> ALL($1::uuid[]))
            FOR UPDATE OF pending SKIP LOCKED;

-- name: EnsureSummary :exec
INSERT INTO session_history_summary (session_id) SELECT unnest($1::uuid[])
            ON CONFLICT DO NOTHING;

-- name: ClearPending :execrows
DELETE FROM session_fold_pending WHERE session_fold_pending.session_id = $1 AND version = $2;
