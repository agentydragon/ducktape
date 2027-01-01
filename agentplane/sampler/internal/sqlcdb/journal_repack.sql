-- name: ListJournalSessions :many
SELECT id FROM sampler_session WHERE id > sqlc.arg(after)::text ORDER BY id LIMIT sqlc.arg(row_limit);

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
-- NO KEY UPDATE, as in LockSession.
SELECT cursor FROM sampler_session WHERE id = sqlc.arg(session_id) FOR NO KEY UPDATE;
