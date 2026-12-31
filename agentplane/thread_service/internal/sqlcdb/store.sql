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
  AND agent_uid = sqlc.arg(agent_uid)::text
  AND (sqlc.arg(agent_name)::text = '' OR agent_name = sqlc.arg(agent_name)::text)
RETURNING thread_id;

-- name: ListThreads :many
WITH visible AS (
    SELECT t.thread_id, COALESCE(r.recorded_at, t.created_at) AS updated_at
    FROM thread t
    LEFT JOIN revision r ON r.thread_id = t.thread_id AND r.change_no = t.last_change
    WHERE (sqlc.arg(include_closed)::boolean OR t.closed_at IS NULL)
      AND (sqlc.arg(is_operator)::boolean OR
          (NOT t.revoked AND t.agent_uid = sqlc.arg(agent_uid)::text
               AND (sqlc.arg(agent_name)::text = '' OR t.agent_name = sqlc.arg(agent_name)::text)))
)
SELECT sqlc.embed(t), v.updated_at::timestamptz AS last_activity_at FROM thread t JOIN visible v USING (thread_id)
WHERE sqlc.arg(after_id)::text = '' OR
      (v.updated_at, v.thread_id) < (
          SELECT updated_at, thread_id FROM visible
          WHERE thread_id = NULLIF(sqlc.arg(after_id)::text, '')::uuid
      )
ORDER BY v.updated_at DESC, v.thread_id DESC LIMIT sqlc.arg(page_size);

-- name: GetThread :one
SELECT sqlc.embed(t), COALESCE(r.recorded_at, t.created_at)::timestamptz AS last_activity_at
FROM thread t LEFT JOIN revision r ON r.thread_id = t.thread_id AND r.change_no = t.last_change
WHERE t.thread_id = sqlc.arg(thread_id)
  AND (sqlc.arg(is_operator)::boolean OR
       (NOT revoked AND agent_uid = sqlc.arg(agent_uid)::text
            AND (sqlc.arg(agent_name)::text = '' OR agent_name = sqlc.arg(agent_name)::text)));

-- name: LockThread :one
SELECT * FROM thread
WHERE thread_id = sqlc.arg(thread_id)
  AND (sqlc.arg(is_operator)::boolean OR
       (NOT revoked AND agent_uid = sqlc.arg(agent_uid)::text
            AND (sqlc.arg(agent_name)::text = '' OR agent_name = sqlc.arg(agent_name)::text)))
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
SELECT * FROM revision
WHERE thread_id = sqlc.arg(thread_id) AND by_agent = sqlc.arg(by_agent) AND request_key = sqlc.arg(request_key)
  AND (action_request_id IS NOT NULL) = sqlc.arg(action_write)::boolean;

-- name: AdvanceHead :exec
UPDATE thread SET last_change = last_change + 1 WHERE thread_id = $1;

-- name: AppendRevision :one
INSERT INTO revision (thread_id, change_no, message_id, position, revision, by_agent, request_key, body, action_request_id, action_execution_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (thread_id, by_agent, request_key) DO NOTHING
RETURNING *;

-- name: SetThreadClosed :exec
WITH changed AS (
    UPDATE thread AS t SET closed_at = CASE WHEN sqlc.arg(closed)::boolean THEN clock_timestamp() END,
        lifecycle_version = t.lifecycle_version + 1
    WHERE t.thread_id = sqlc.arg(thread_id)
    RETURNING t.thread_id, t.lifecycle_version, t.last_change
)
INSERT INTO thread_transition (thread_id, lifecycle_version, after_change, closed)
SELECT c.thread_id, c.lifecycle_version, c.last_change, sqlc.arg(closed)::boolean FROM changed c;
