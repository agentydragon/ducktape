-- name: AdvanceIdentity :one
UPDATE identity_revision SET revision = revision + 1 RETURNING revision;

-- name: ReplayIdentity :one
SELECT uid, name, description, revision, operator_issuer, operator_subject, request_digest, (deleted_at IS NOT NULL)::boolean AS deleted FROM identity
    WHERE idempotency_key = $1;

-- name: IdentityExists :one
SELECT EXISTS (SELECT 1 FROM identity WHERE name = $1 AND deleted_at IS NULL);

-- name: InsertIdentity :execrows
INSERT INTO identity (uid, name, description, idempotency_key, request_digest, revision, operator_issuer, operator_subject, created_at)
VALUES (sqlc.arg(uid), sqlc.arg(name), sqlc.arg(description), sqlc.narg(idempotency_key), sqlc.narg(request_digest),
    sqlc.arg(revision), sqlc.narg(operator_issuer), sqlc.narg(operator_subject), now())
ON CONFLICT (operator_issuer, operator_subject) WHERE deleted_at IS NULL DO NOTHING;

-- name: IdentityByName :one
SELECT uid, name, description, revision, operator_issuer, operator_subject FROM identity WHERE name = $1 AND deleted_at IS NULL;

-- name: IdentityByUID :one
SELECT uid, name, description, revision, operator_issuer, operator_subject FROM identity WHERE uid = $1 AND deleted_at IS NULL;

-- name: LockIdentity :one
SELECT uid, name, description, revision, operator_issuer, operator_subject FROM identity WHERE name = $1 AND deleted_at IS NULL FOR UPDATE;

-- name: LockIdentityByUID :one
SELECT uid, name, description, revision, operator_issuer, operator_subject FROM identity WHERE uid = $1 AND deleted_at IS NULL FOR UPDATE;

-- name: DeleteIdentity :exec
UPDATE identity SET deleted_at = now(), revision = $2 WHERE uid = $1;

-- name: LiveIdentities :many
SELECT uid, name, description, revision, operator_issuer, operator_subject FROM identity WHERE deleted_at IS NULL;

-- name: DeletedVersions :many
SELECT uid, revision FROM identity WHERE deleted_at IS NOT NULL AND uid = ANY($1::uuid[]);
