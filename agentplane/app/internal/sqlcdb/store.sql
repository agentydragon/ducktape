-- name: OpenSessionMetadata :one
INSERT INTO session_metadata (id, created_at)
VALUES ($1, $2)
ON CONFLICT (id) DO NOTHING
RETURNING id;

-- name: GetSessionMetadata :one
SELECT id, created_at, name
FROM session_metadata WHERE id = $1;

-- name: ListSessionMetadata :many
SELECT id, created_at, name FROM session_metadata
    WHERE (NOT sqlc.arg(has_cursor)::boolean OR (created_at,id)<(sqlc.arg(cursor_at)::timestamptz,sqlc.arg(cursor_id)::uuid)) ORDER BY created_at DESC,id DESC LIMIT sqlc.arg(limit_count);

-- name: RenameSession :one
INSERT INTO session_metadata (id, created_at, name)
VALUES ($1, $3, $2)
ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name
RETURNING id, created_at, name;
