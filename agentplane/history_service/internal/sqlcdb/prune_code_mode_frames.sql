-- name: PruneCandidates :many
WITH candidates AS MATERIALIZED (
        SELECT cursor,octet_length(payload) AS bytes FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND session_event.cursor>sqlc.arg(after_cursor) AND session_event.cursor<=sqlc.arg(through_cursor) ORDER BY cursor LIMIT sqlc.arg(page_size)
    ), prefix AS (
        SELECT cursor,bytes,sum(bytes) OVER (ORDER BY cursor) AS total,row_number() OVER (ORDER BY cursor) AS ordinal FROM candidates
    )
    SELECT e.cursor,e.compactable,pfx.bytes>sqlc.arg(max_bytes)::bigint AS oversized,CASE WHEN pfx.bytes<=sqlc.arg(max_bytes)::bigint THEN e.payload END::bytea AS payload,pg_column_size(e.payload)
    FROM prefix AS pfx JOIN session_event e ON e.session_id=$1 AND e.cursor=pfx.cursor
    WHERE pfx.total<=sqlc.arg(max_bytes)::bigint OR pfx.ordinal=1 ORDER BY e.cursor;

-- name: ReplaceFrames :execrows
UPDATE session_event e SET payload=p.replacement
            FROM (SELECT unnest(sqlc.arg(cursors)::bigint[]) AS cursor, unnest(sqlc.arg(originals)::bytea[]) AS original, unnest(sqlc.arg(replacements)::bytea[]) AS replacement, unnest(sqlc.arg(compactable)::boolean[]) AS compactable) AS p
            WHERE e.session_id=$1 AND e.kind=$2 AND e.cursor=p.cursor AND e.payload=p.original AND e.compactable=p.compactable;

-- name: PrunedSize :one
SELECT COALESCE(sum(pg_column_size(payload)),0)::bigint AS total FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor=ANY($2::bigint[]);

-- name: PruneBlock :one
SELECT first_cursor,last_cursor,kind,cursors,sizes,
        CASE WHEN octet_length(payload)<=sqlc.arg(max_bytes)::integer THEN payload END::bytea AS payload,pg_column_size(payload)
        FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=$2 AND session_event_block.first_cursor>sqlc.arg(after_cursor) AND session_event_block.first_cursor<=sqlc.arg(through_cursor) ORDER BY first_cursor LIMIT 1;

-- name: ReplaceBlock :execrows
UPDATE session_event_block SET sizes=sqlc.arg(new_sizes),payload=sqlc.arg(new_payload)
            WHERE session_id=$1 AND first_cursor=$2 AND last_cursor=$3 AND kind=$4 AND cursors=$5 AND sizes=sqlc.arg(original_sizes) AND payload=sqlc.arg(original_payload);

-- name: BlockBytes :one
SELECT pg_column_size(payload) FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.first_cursor=$2;
