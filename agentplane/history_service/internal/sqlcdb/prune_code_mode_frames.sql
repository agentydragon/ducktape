-- name: PruneEnd :one
SELECT last_cursor FROM session_history WHERE id=$1;

-- name: PruneCandidates :many
WITH candidates AS MATERIALIZED (
        SELECT cursor,octet_length(payload) AS bytes FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND session_event.cursor>$3 AND session_event.cursor<=$4 ORDER BY cursor LIMIT $5
    ), prefix AS (
        SELECT cursor,bytes,sum(bytes) OVER (ORDER BY cursor) AS total,row_number() OVER (ORDER BY cursor) AS ordinal FROM candidates
    )
    SELECT e.cursor,e.compactable,pfx.bytes>$6::bigint,CASE WHEN pfx.bytes<=$6::bigint THEN e.payload END::bytea AS payload,pg_column_size(e.payload)
    FROM prefix AS pfx JOIN session_event e ON e.session_id=$1 AND e.cursor=pfx.cursor
    WHERE pfx.total<=$6::bigint OR pfx.ordinal=1 ORDER BY e.cursor;

-- name: ReplaceFrames :execrows
UPDATE session_event e SET payload=p.replacement
            FROM (SELECT unnest($3::bigint[]) AS cursor, unnest($4::bytea[]) AS original, unnest($5::bytea[]) AS replacement, unnest($6::boolean[]) AS compactable) AS p
            WHERE e.session_id=$1 AND e.kind=$2 AND e.cursor=p.cursor AND e.payload=p.original AND e.compactable=p.compactable;

-- name: PrunedSize :one
SELECT COALESCE(sum(pg_column_size(payload)),0)::bigint AS total FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor=ANY($2::bigint[]);

-- name: PruneBlock :one
SELECT first_cursor,last_cursor,kind,cursors,sizes,
        CASE WHEN octet_length(payload)<=$5::integer THEN payload END::bytea AS payload,pg_column_size(payload)
        FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=$2 AND session_event_block.first_cursor>$3 AND session_event_block.first_cursor<=$4 ORDER BY first_cursor LIMIT 1;

-- name: ReplaceBlock :execrows
UPDATE session_event_block SET sizes=$8,payload=$9
            WHERE session_id=$1 AND first_cursor=$2 AND last_cursor=$3 AND kind=$4 AND cursors=$5 AND sizes=$6 AND payload=$7;

-- name: BlockBytes :one
SELECT pg_column_size(payload) FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.first_cursor=$2;
