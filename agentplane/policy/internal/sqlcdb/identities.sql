-- name: AdvanceIdentity :one
UPDATE identity_revision SET revision = revision + 1 RETURNING revision;

-- name: ReplayIdentity :one
SELECT uid, name, description, revision, request_digest, (deleted_at IS NOT NULL)::boolean AS deleted FROM identity
    WHERE idempotency_key = $1;

-- name: IdentityExists :one
SELECT EXISTS (SELECT 1 FROM identity WHERE name = $1 AND deleted_at IS NULL);

-- name: InsertIdentity :exec
INSERT INTO identity (uid, name, description, idempotency_key, request_digest, revision, created_at)
VALUES ($1, $2, $3, $4, $5, $6, now());

-- name: IdentityByName :one
SELECT uid, name, description, revision FROM identity WHERE name = $1 AND deleted_at IS NULL;

-- name: IdentityByUID :one
SELECT uid, name, description, revision FROM identity WHERE uid = $1 AND deleted_at IS NULL;

-- name: LockIdentity :one
SELECT uid, name, description, revision FROM identity WHERE name = $1 AND deleted_at IS NULL FOR UPDATE;

-- name: LockIdentityByUID :one
SELECT uid, name, description, revision FROM identity WHERE uid = $1 AND deleted_at IS NULL FOR UPDATE;

-- name: DeleteIdentity :exec
UPDATE identity SET deleted_at = now(), revision = $2 WHERE uid = $1;

-- name: LiveIdentities :many
SELECT uid, name, description, revision FROM identity WHERE deleted_at IS NULL;

-- name: DeletedVersions :many
SELECT uid, revision FROM identity WHERE deleted_at IS NOT NULL AND uid = ANY($1::uuid[]);
