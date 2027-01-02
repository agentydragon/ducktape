-- name: LoadSummary :one
SELECT first_event_at, last_event_at, last_turn_status, attached, ended, idle_since, executor_environment_uids
        FROM session_history_summary WHERE session_id = $1;

-- name: StoreSummary :exec
UPDATE session_history_summary
        SET first_event_at = $2, last_event_at = $3, last_turn_status = $4, attached = sqlc.arg(attached)::bytea, ended = sqlc.arg(ended),
            idle_since = sqlc.arg(idle_since), executor_environment_uids = COALESCE(sqlc.arg(executor_environment_uids)::uuid[], '{}')
        WHERE session_id = $1;

-- name: RecordModelActivity :exec
UPDATE session_history_summary SET last_model_activity_at = $2 WHERE session_id = $1;
