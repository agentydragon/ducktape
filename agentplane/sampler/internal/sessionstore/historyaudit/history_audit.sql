-- name: SessionBinding :one
SELECT source_id, last_cursor, feed_state, writer_service_uri, execution_identity_name, execution_identity_uid,
    environment_name, environment_uid
FROM session_history WHERE id = sqlc.arg(session_id)::text::uuid;

-- name: EventRowSizes :many
SELECT cursor, octet_length(payload)::bigint AS stored_bytes FROM session_event
WHERE session_id = sqlc.arg(session_id)::text::uuid AND cursor = ANY(sqlc.arg(cursors)::bigint[])
LIMIT sqlc.arg(row_limit);

-- name: EventBlockSizes :many
-- Select blocks by cursor membership, with interval bounds to keep the page seek bounded. Membership
-- includes sparse blocks of every kind that cross the page boundary.
SELECT first_cursor, last_cursor, octet_length(payload)::bigint AS stored_bytes FROM session_event_block
WHERE session_id = sqlc.arg(session_id)::text::uuid AND first_cursor <= sqlc.arg(last)::bigint
    AND last_cursor >= sqlc.arg(first)::bigint AND cursors && sqlc.arg(cursors)::bigint[]
LIMIT sqlc.arg(row_limit);

-- name: EventRows :many
SELECT cursor, kind, payload FROM session_event
WHERE session_id = sqlc.arg(session_id)::text::uuid AND cursor = ANY(sqlc.arg(cursors)::bigint[])
ORDER BY cursor;

-- name: EventBlocks :many
SELECT first_cursor, last_cursor, kind, cursors, sizes, payload FROM session_event_block
WHERE session_id = sqlc.arg(session_id)::text::uuid AND first_cursor = ANY(sqlc.arg(first_cursors)::bigint[])
ORDER BY first_cursor;

-- name: SettledRanges :many
SELECT first_cursor, last_cursor FROM session_event_settled_range
WHERE session_id = sqlc.arg(session_id)::text::uuid AND first_cursor <= sqlc.arg(last)::bigint AND last_cursor >= sqlc.arg(first)::bigint
ORDER BY first_cursor;

-- name: RemovedRanges :many
SELECT first_cursor, last_cursor FROM session_event_removed_range
WHERE session_id = sqlc.arg(session_id)::text::uuid AND first_cursor <= sqlc.arg(last)::bigint AND last_cursor >= sqlc.arg(first)::bigint
ORDER BY first_cursor;
