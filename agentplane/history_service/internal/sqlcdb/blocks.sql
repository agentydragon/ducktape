-- name: EventPayloads :many
SELECT cursor,payload FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor=ANY($2::bigint[]);

-- name: EventBlocks :many
SELECT first_cursor,last_cursor,kind,cursors,sizes,payload
            FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.first_cursor=ANY($2::bigint[]);

-- name: CountEventPayloads :one
SELECT count(*),COALESCE(sum(size),0)::bigint AS total FROM (
        SELECT octet_length(payload) AS size FROM session_event WHERE session_event.session_id=$1 AND cursor BETWEEN sqlc.arg(first_cursor) AND sqlc.arg(last_cursor)
        UNION ALL
        SELECT e.size FROM session_event_block b CROSS JOIN LATERAL (SELECT unnest(b.cursors) AS cursor, unnest(b.sizes) AS size) AS e
        WHERE b.session_id=$1 AND b.first_cursor<=sqlc.arg(last_cursor) AND b.last_cursor>=sqlc.arg(first_cursor) AND e.cursor BETWEEN sqlc.arg(first_cursor) AND sqlc.arg(last_cursor)
    ) events;

-- name: DeleteEvents :exec
DELETE FROM session_event e WHERE session_id=$1 AND EXISTS (
        SELECT FROM (SELECT unnest(sqlc.arg(firsts)::bigint[]) AS lo, unnest(sqlc.arg(lasts)::bigint[]) AS hi) AS r WHERE e.cursor BETWEEN r.lo AND r.hi);

-- name: AffectedBlocks :many
SELECT first_cursor,payload FROM session_event_block b WHERE session_id=$1 AND EXISTS (
        SELECT FROM (SELECT unnest(sqlc.arg(firsts)::bigint[]) AS lo, unnest(sqlc.arg(lasts)::bigint[]) AS hi) AS r WHERE b.first_cursor<=r.hi AND b.last_cursor>=r.lo);

-- name: DeleteBlock :exec
DELETE FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.first_cursor=$2;

-- name: RestoreEvent :exec
INSERT INTO session_event(session_id,cursor,kind,payload) VALUES($1,$2,$3,$4);

-- name: EventsForward :many
SELECT cursor,kind,octet_length(payload)::integer AS bytes FROM session_event
WHERE session_id=$1 AND cursor>sqlc.arg(after_cursor)::bigint AND cursor<=sqlc.arg(through_cursor)::bigint
ORDER BY cursor ASC LIMIT sqlc.arg(page_size)::int;

-- name: KindEventsForward :many
-- Up to page_size rows of each kind, one index seek per kind.
SELECT e.cursor,e.kind,e.bytes FROM unnest(sqlc.arg(kinds)::integer[]) k(kind)
CROSS JOIN LATERAL (SELECT cursor,kind,octet_length(payload)::integer AS bytes FROM session_event
    WHERE session_event.session_id=$1 AND session_event.kind=k.kind
    AND session_event.cursor>sqlc.arg(after_cursor)::bigint AND session_event.cursor<=sqlc.arg(through_cursor)::bigint
    ORDER BY session_event.cursor ASC LIMIT sqlc.arg(page_size)::int) e;

-- name: BlocksForward :many
-- Per kind, the block straddling after_cursor, then the following blocks until they hold page_size entries.
-- stored_bytes reads the payload's length from its TOAST pointer without fetching it.
SELECT b.first_cursor,k.kind::integer AS kind,b.cursors,b.sizes,b.stored_bytes FROM unnest(sqlc.arg(kinds)::integer[]) k(kind)
CROSS JOIN LATERAL ((SELECT first_cursor,cursors,sizes,octet_length(payload) AS stored_bytes FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=k.kind
                AND session_event_block.first_cursor<=sqlc.arg(after_cursor)::bigint ORDER BY first_cursor DESC LIMIT 1)
            UNION ALL
            (SELECT first_cursor,cursors,sizes,stored_bytes FROM (SELECT first_cursor,cursors,sizes,octet_length(payload) AS stored_bytes,sum(cardinality(cursors)) OVER (ORDER BY first_cursor)-cardinality(cursors) AS before
                FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=k.kind
                AND session_event_block.first_cursor>sqlc.arg(after_cursor)::bigint AND session_event_block.first_cursor<=sqlc.arg(through_cursor)::bigint
                ORDER BY first_cursor LIMIT sqlc.arg(page_size)::int) w WHERE w.before<sqlc.arg(page_size)::int)) b ORDER BY k.kind,b.first_cursor ASC;

-- name: EventsReverse :many
SELECT cursor,kind,octet_length(payload)::integer AS bytes FROM session_event
WHERE session_id=$1 AND cursor>sqlc.arg(after_cursor)::bigint AND cursor<=sqlc.arg(through_cursor)::bigint
ORDER BY cursor DESC LIMIT sqlc.arg(page_size)::int;

-- name: KindEventsReverse :many
-- The last page_size rows of each kind, one index seek per kind.
SELECT e.cursor,e.kind,e.bytes FROM unnest(sqlc.arg(kinds)::integer[]) k(kind)
CROSS JOIN LATERAL (SELECT cursor,kind,octet_length(payload)::integer AS bytes FROM session_event
    WHERE session_event.session_id=$1 AND session_event.kind=k.kind
    AND session_event.cursor>sqlc.arg(after_cursor)::bigint AND session_event.cursor<=sqlc.arg(through_cursor)::bigint
    ORDER BY session_event.cursor DESC LIMIT sqlc.arg(page_size)::int) e;

-- name: BlocksReverse :many
-- Per kind, the block straddling through_cursor, then the preceding blocks until they hold page_size entries.
SELECT b.first_cursor,k.kind::integer AS kind,b.cursors,b.sizes,b.stored_bytes FROM unnest(sqlc.arg(kinds)::integer[]) k(kind)
CROSS JOIN LATERAL ((SELECT first_cursor,cursors,sizes,octet_length(payload) AS stored_bytes FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=k.kind
                AND session_event_block.last_cursor>sqlc.arg(through_cursor)::bigint ORDER BY last_cursor LIMIT 1)
            UNION ALL
            (SELECT first_cursor,cursors,sizes,stored_bytes FROM (SELECT first_cursor,cursors,sizes,octet_length(payload) AS stored_bytes,sum(cardinality(cursors)) OVER (ORDER BY last_cursor DESC)-cardinality(cursors) AS before
                FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=k.kind
                AND session_event_block.last_cursor<=sqlc.arg(through_cursor)::bigint AND session_event_block.last_cursor>sqlc.arg(after_cursor)::bigint
                ORDER BY last_cursor DESC LIMIT sqlc.arg(page_size)::int) w WHERE w.before<sqlc.arg(page_size)::int)) b ORDER BY k.kind,b.first_cursor DESC;

-- name: CountKindsInRanges :many
-- Retained entries by kind within each [lo, hi] cursor range, keyed by lo. A kind's blocks never
-- overlap, so the block straddling lo is the last one of that kind starting before it. A block
-- inside the range counts whole; only the blocks straddling lo or hi are unnested.
SELECT r.lo::bigint AS first_cursor,k.kind::integer AS kind,sum(b.entries)::bigint AS entries
FROM (SELECT unnest(sqlc.arg(firsts)::bigint[]) AS lo,unnest(sqlc.arg(lasts)::bigint[]) AS hi) AS r
CROSS JOIN (SELECT unnest(sqlc.arg(kinds)::integer[]) AS kind) AS k
CROSS JOIN LATERAL ((SELECT (SELECT count(*) FROM unnest(cursors) c WHERE c BETWEEN r.lo AND r.hi) AS entries
                FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=k.kind
                AND session_event_block.first_cursor<r.lo ORDER BY first_cursor DESC LIMIT 1)
            UNION ALL
            (SELECT CASE WHEN last_cursor<=r.hi THEN cardinality(cursors)::bigint ELSE (SELECT count(*) FROM unnest(cursors) c WHERE c<=r.hi) END
                FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=k.kind
                AND session_event_block.first_cursor>=r.lo AND session_event_block.first_cursor<=r.hi)) AS b
GROUP BY r.lo,k.kind
UNION ALL
SELECT r.lo::bigint,e.kind::integer,count(*)::bigint
FROM (SELECT unnest(sqlc.arg(firsts)::bigint[]) AS lo,unnest(sqlc.arg(lasts)::bigint[]) AS hi) AS r
JOIN session_event e ON e.session_id=$1 AND e.cursor BETWEEN r.lo AND r.hi
GROUP BY r.lo,e.kind;
