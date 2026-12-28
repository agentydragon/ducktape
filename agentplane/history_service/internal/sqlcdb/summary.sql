-- name: LoadSummary :one
SELECT first_event_at, last_event_at, last_turn_status, attached, "end", idle_since
        FROM session_history_summary WHERE session_id = $1;

-- name: StoreSummary :exec
UPDATE session_history_summary
        SET first_event_at = $2, last_event_at = $3, last_turn_status = $4, attached = sqlc.arg(attached)::bytea, "end" = sqlc.arg(end_state)::json,
            idle_since = sqlc.arg(idle_since)
        WHERE session_id = $1;

-- name: RecordModelActivity :exec
UPDATE session_history_summary SET last_model_activity_at = $2 WHERE session_id = $1;
