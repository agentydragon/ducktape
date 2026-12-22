-- name: AppendEvent :exec
INSERT INTO session_event(session_id,cursor,payload,kind,compactable) VALUES($1,$2,$3,$4,$5);

-- name: ReadTail :many
SELECT cursor,octet_length(payload),pg_column_size(payload) FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND compactable AND session_event.cursor>COALESCE(
            (SELECT last_cursor FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=$2 ORDER BY last_cursor DESC LIMIT 1),0)
        ORDER BY cursor LIMIT $3;

-- name: InsertBlock :exec
INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
                VALUES($1,$2,$3,$4,$5,$6,$7);

-- name: DeleteEventsByCursor :execrows
DELETE FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor=ANY($2::bigint[]);

-- name: MarkTail :exec
UPDATE session_event SET compactable=false WHERE session_id=$1 AND cursor=ANY($2::bigint[]);

-- name: PackFrames :many
SELECT payload FROM session_event WHERE session_id=$1 AND cursor=ANY($2::bigint[]) ORDER BY cursor;
