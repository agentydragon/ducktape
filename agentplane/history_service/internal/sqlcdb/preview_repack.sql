-- name: LastCursor :one
SELECT last_cursor FROM session_history WHERE id=$1;

-- name: RawPage :many
SELECT cursor,octet_length(payload),pg_column_size(payload) FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND session_event.cursor>sqlc.arg(after_cursor) AND session_event.cursor<=sqlc.arg(through_cursor) ORDER BY cursor LIMIT sqlc.arg(page_size);

-- name: PreviewBlock :one
SELECT first_cursor,last_cursor,kind,cursors,sizes,payload,pg_column_size(payload)
        FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=$2 AND session_event_block.first_cursor>sqlc.arg(after_cursor) AND session_event_block.first_cursor<=sqlc.arg(through_cursor)
        ORDER BY first_cursor LIMIT 1;
