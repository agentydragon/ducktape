-- name: LoadSummary :one
SELECT first_event_at, last_event_at, last_turn_status, attached, "end", idle_since
        FROM thread_history_summary WHERE thread_id = $1;

-- name: StoreSummary :exec
UPDATE thread_history_summary
        SET first_event_at = $2, last_event_at = $3, last_turn_status = $4, attached = $5::json, "end" = $6::json,
            idle_since = $7
        WHERE thread_id = $1;

-- name: RecordModelActivity :exec
UPDATE thread_history_summary SET last_model_activity_at = $2 WHERE thread_id = $1;
