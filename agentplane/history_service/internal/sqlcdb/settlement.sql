-- name: ConfigureSettlement :exec
SELECT set_config('lock_timeout',$1,true);

-- name: LockCompletion :one
SELECT EXISTS (SELECT FROM session_event_settlement WHERE session_event_settlement.session_id = $1 AND session_event_settlement.completion_cursor = $2);

-- name: LockThread :one
SELECT projection_epoch FROM thread_checkpoint WHERE thread_id = $1;

-- name: RemoveRange :exec
INSERT INTO session_event_removed_range (session_id, first_cursor, last_cursor)
            VALUES ($1, $2, $3);

-- name: SettlementBounds :one
SELECT last_cursor, protected_through FROM session_history WHERE id = $1;

-- name: LockSettlementBounds :one
SELECT last_cursor, protected_through FROM session_history WHERE id = $1 FOR UPDATE;
