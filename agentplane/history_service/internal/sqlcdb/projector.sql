-- name: CheckpointCursor :one
SELECT through_cursor FROM thread_checkpoint WHERE thread_id = $1;
