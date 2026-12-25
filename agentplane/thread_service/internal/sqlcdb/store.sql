-- name: CreateThread :one
INSERT INTO thread (thread_id, agent_name, agent_uid)
VALUES (sqlc.arg(thread_id), NULLIF(sqlc.arg(agent_name)::text, ''), NULLIF(sqlc.arg(agent_uid)::text, ''))
ON CONFLICT (thread_id) DO UPDATE SET thread_id = EXCLUDED.thread_id
WHERE thread.agent_name IS NOT DISTINCT FROM EXCLUDED.agent_name
  AND thread.agent_uid IS NOT DISTINCT FROM EXCLUDED.agent_uid
RETURNING *;

-- name: RevokeParticipant :one
UPDATE thread SET revoked = true
WHERE thread_id = sqlc.arg(thread_id)
  AND agent_name = sqlc.arg(agent_name)::text AND agent_uid = sqlc.arg(agent_uid)::text
RETURNING thread_id;

-- name: ListThreads :many
SELECT * FROM thread
WHERE (sqlc.arg(is_operator)::boolean OR
       (NOT revoked AND agent_name = sqlc.arg(agent_name)::text AND agent_uid = sqlc.arg(agent_uid)::text))
  AND thread_id > COALESCE(NULLIF(sqlc.arg(after_id)::text, '')::uuid, '00000000-0000-0000-0000-000000000000')
ORDER BY thread_id LIMIT sqlc.arg(page_size);

-- name: GetThread :one
SELECT * FROM thread
WHERE thread_id = sqlc.arg(thread_id)
  AND (sqlc.arg(is_operator)::boolean OR
       (NOT revoked AND agent_name = sqlc.arg(agent_name)::text AND agent_uid = sqlc.arg(agent_uid)::text));

-- name: LockThread :one
SELECT * FROM thread
WHERE thread_id = sqlc.arg(thread_id)
  AND (sqlc.arg(is_operator)::boolean OR
       (NOT revoked AND agent_name = sqlc.arg(agent_name)::text AND agent_uid = sqlc.arg(agent_uid)::text))
FOR UPDATE;

-- name: GetRevision :one
SELECT * FROM revision
WHERE thread_id = sqlc.arg(thread_id) AND message_id = sqlc.arg(message_id)
  AND (sqlc.arg(revision)::bigint = 0 OR revision = sqlc.arg(revision))
  AND change_no <= sqlc.arg(head)
ORDER BY revision DESC LIMIT 1;

-- name: LatestMessages :many
SELECT DISTINCT ON (position) * FROM revision
WHERE thread_id = sqlc.arg(thread_id) AND change_no <= sqlc.arg(head)
  AND (sqlc.arg(before_position)::bigint = 0 OR position < sqlc.arg(before_position))
ORDER BY position DESC, revision DESC LIMIT sqlc.arg(page_size);

-- name: Changes :many
SELECT * FROM revision
WHERE thread_id = sqlc.arg(thread_id) AND change_no <= sqlc.arg(head)
  AND change_no > sqlc.arg(after_change)
ORDER BY change_no LIMIT sqlc.arg(page_size);

-- name: MutationReceipt :one
SELECT * FROM revision WHERE thread_id = $1 AND by_agent = $2 AND request_key = $3;

-- name: AdvanceHead :exec
UPDATE thread SET last_change = last_change + 1 WHERE thread_id = $1;

-- name: AppendRevision :one
INSERT INTO revision (thread_id, change_no, message_id, position, revision, by_agent, request_key, body)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;
