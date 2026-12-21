-- name: RepackRows :many
SELECT cursor,kind,payload FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor=ANY($2::bigint[]) ORDER BY cursor;

-- name: RepackEnd :one
SELECT COALESCE(max(recorded_position),0)::bigint FROM session_history;

-- name: RepackStart :one
SELECT COALESCE(max(recorded_position),0)::bigint FROM session_history;

-- name: LockRepack :one
SELECT last_cursor FROM session_history WHERE id=$1;

-- name: FindRepackBlock :one
SELECT first_cursor,last_cursor,kind,cursors,sizes,payload,pg_column_size(payload)
        FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=$2 AND session_event_block.first_cursor<=$3 AND session_event_block.last_cursor>$4
        ORDER BY first_cursor LIMIT 1;

-- name: ConfigureRepack :exec
SELECT set_config('lock_timeout',$1,true),set_config('transaction_timeout',$2,true);

-- name: CutSize :one
SELECT octet_length(payload) FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND session_event.cursor>$3 AND session_event.cursor<=$4 ORDER BY cursor LIMIT 1;

-- name: HasOverlap :one
SELECT EXISTS(SELECT FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND cursor BETWEEN $3 AND $4);

-- name: CurrentBlock :one
SELECT first_cursor,last_cursor,kind,cursors,sizes,payload
                FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.first_cursor=$2;

-- name: HasRemoved :one
SELECT EXISTS(
                SELECT FROM session_event_removed_range r WHERE r.session_id=$1 AND EXISTS
                    (SELECT FROM unnest($2::bigint[]) c WHERE c BETWEEN r.first_cursor AND r.last_cursor)
                UNION ALL
                SELECT FROM session_event_settled_range r WHERE r.session_id=$1 AND EXISTS
                    (SELECT FROM unnest($2::bigint[]) c WHERE c BETWEEN r.first_cursor AND r.last_cursor));

-- name: DeleteRepackBlock :exec
DELETE FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.first_cursor=$2;

-- name: NextRaw :many
SELECT cursor,octet_length(payload),pg_column_size(payload) FROM session_event WHERE session_event.session_id=$1 AND session_event.kind=$2 AND session_event.cursor>$3 AND session_event.cursor<=$4 ORDER BY cursor LIMIT $5;

-- name: RepackCandidates :many
SELECT cursor,kind,payload FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor=ANY($2::bigint[]) ORDER BY cursor;

-- name: HasRemovedRanges :one
SELECT EXISTS(
            SELECT FROM session_event_removed_range r WHERE r.session_id=$1 AND EXISTS
                (SELECT FROM unnest($2::bigint[]) c WHERE c BETWEEN r.first_cursor AND r.last_cursor)
            UNION ALL
            SELECT FROM session_event_settled_range r WHERE r.session_id=$1 AND EXISTS
                (SELECT FROM unnest($2::bigint[]) c WHERE c BETWEEN r.first_cursor AND r.last_cursor));

-- name: HasBlocks :one
SELECT EXISTS(SELECT FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=$2 AND session_event_block.first_cursor<=$3 AND session_event_block.last_cursor>=$4);

-- name: InsertRepackedBlock :exec
INSERT INTO session_event_block
                (session_id,first_cursor,last_cursor,kind,cursors,sizes,payload) VALUES($1,$2,$3,$4,$5,$6,$7);

-- name: DeleteRepacked :exec
DELETE FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor=ANY($2::bigint[]);

-- name: MarkRepacked :exec
UPDATE session_event SET compactable=false WHERE session_id=$1 AND compactable AND cursor=ANY($2::bigint[]);
