-- name: CheckpointCursor :one
SELECT through_cursor FROM session_view_checkpoint WHERE session_id = $1;
