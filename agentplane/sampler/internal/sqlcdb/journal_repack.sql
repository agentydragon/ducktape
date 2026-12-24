-- name: ListJournalSessions :many
SELECT id FROM sampler_session WHERE id > sqlc.arg(after)::text ORDER BY id LIMIT sqlc.arg(row_limit);

-- name: RepackSources :many
WITH storage AS (
    SELECT e.sequence AS first_sequence, e.sequence AS last_sequence, e.entry AS payload, FALSE AS is_block,
        octet_length(e.entry) AS stored_bytes
    FROM sampler_event e
    WHERE e.session_id = sqlc.arg(session_id)::text AND e.sequence > sqlc.arg(through)::bigint AND e.sequence <= sqlc.arg(opening)::bigint
    UNION ALL
    SELECT b.first_sequence, b.last_sequence, b.payload, TRUE, octet_length(b.payload)
    FROM sampler_event_block b
    WHERE b.session_id = sqlc.arg(session_id)::text AND b.first_sequence <= sqlc.arg(opening)::bigint
        AND b.last_sequence > sqlc.arg(through)::bigint
), limited AS (
    SELECT storage.first_sequence, storage.last_sequence, storage.payload, storage.is_block, storage.stored_bytes
    FROM storage ORDER BY storage.first_sequence LIMIT sqlc.arg(max_entries)::bigint
), ordered AS (
    SELECT limited.first_sequence, limited.last_sequence, limited.payload, limited.is_block, limited.stored_bytes,
        row_number() OVER (ORDER BY limited.first_sequence) AS ordinal,
        sum(limited.stored_bytes) OVER (ORDER BY limited.first_sequence ROWS UNBOUNDED PRECEDING) AS cumulative_bytes
    FROM limited
)
SELECT ordered.first_sequence::bigint AS first_sequence, ordered.last_sequence::bigint AS last_sequence,
    (CASE WHEN ordered.cumulative_bytes <= sqlc.arg(max_bytes)::bigint THEN ordered.payload END)::bytea AS payload,
    ordered.is_block::bool AS is_block, ordered.stored_bytes::bigint AS stored_bytes
FROM ordered
WHERE ordered.ordinal <= sqlc.arg(max_entries)::bigint
    AND (ordered.cumulative_bytes <= sqlc.arg(max_bytes)::bigint OR ordered.ordinal = 1
        OR ordered.cumulative_bytes - ordered.stored_bytes <= sqlc.arg(max_bytes)::bigint)
ORDER BY ordered.first_sequence;

-- Batch verification and replacement use the same inclusive cursor range.
-- name: RepackStorage :many
SELECT e.sequence::bigint AS first_sequence, e.sequence::bigint AS last_sequence, e.entry AS payload, FALSE AS is_block
FROM sampler_event e
WHERE e.session_id = sqlc.arg(session_id)::text AND e.sequence BETWEEN sqlc.arg(first)::bigint AND sqlc.arg(last)::bigint
UNION ALL
SELECT b.first_sequence::bigint, b.last_sequence::bigint, b.payload, TRUE
FROM sampler_event_block b
WHERE b.session_id = sqlc.arg(session_id)::text AND b.first_sequence <= sqlc.arg(last)::bigint AND b.last_sequence >= sqlc.arg(first)::bigint
ORDER BY 1;

-- name: DeleteRepackEvents :execrows
DELETE FROM sampler_event WHERE session_id = sqlc.arg(session_id) AND sequence = ANY(sqlc.arg(sequences)::bigint[]);

-- name: DeleteRepackBlocks :execrows
DELETE FROM sampler_event_block WHERE session_id = sqlc.arg(session_id) AND first_sequence = ANY(sqlc.arg(firsts)::bigint[]);

-- name: InsertRepackEvents :execrows
INSERT INTO sampler_event (session_id, sequence, entry)
SELECT sqlc.arg(session_id), unnest(sqlc.arg(sequences)::integer[]), unnest(sqlc.arg(entries)::bytea[]);

-- name: InsertRepackBlocks :execrows
INSERT INTO sampler_event_block (session_id, first_sequence, last_sequence, payload)
SELECT sqlc.arg(session_id), unnest(sqlc.arg(firsts)::integer[]), unnest(sqlc.arg(lasts)::integer[]), unnest(sqlc.arg(payloads)::bytea[]);

-- name: SetLockTimeout :exec
SELECT set_config('lock_timeout', sqlc.arg(timeout)::text, true);

-- name: LockSessionConversationPending :one
SELECT (pending_intent_id IS NOT NULL)::bool FROM sampler_conversation
WHERE id = (SELECT s.conversation_id FROM sampler_session s WHERE s.id = sqlc.arg(session_id)) FOR UPDATE;

-- name: LockSessionCursor :one
SELECT cursor FROM sampler_session WHERE id = sqlc.arg(session_id) FOR UPDATE;
