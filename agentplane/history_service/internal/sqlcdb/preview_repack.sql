-- name: PreviewEnd :one
SELECT last_cursor FROM session_history WHERE id=$1;

-- name: RawPage :many
SELECT cursor,octet_length(payload),pg_column_size(payload) FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND session_event.cursor>$3 AND session_event.cursor<=$4 ORDER BY cursor LIMIT $5;

-- name: PreviewBlock :one
SELECT first_cursor,last_cursor,kind,cursors,sizes,payload,pg_column_size(payload)
        FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=$2 AND session_event_block.first_cursor>$3 AND session_event_block.first_cursor<=$4
        ORDER BY first_cursor LIMIT 1;
