-- name: ListConnections :many
SELECT * FROM external_connection ORDER BY created_at, id LIMIT sqlc.arg(page_size)::bigint;

-- name: ListConnectionsAfter :many
SELECT *
FROM external_connection
WHERE (created_at, id) > (sqlc.arg(after_time)::timestamptz, sqlc.arg(after_id)::uuid)
ORDER BY created_at, id
LIMIT sqlc.arg(page_size)::bigint;

-- name: FindConnections :many
SELECT * FROM external_connection WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: LockConnection :one
SELECT * FROM external_connection WHERE id = $1 FOR UPDATE;

-- name: ConnectionVersions :many
SELECT id, version FROM external_connection;

-- name: UpdateConnection :exec
UPDATE external_connection SET display_name = sqlc.arg(display_name), bound_identity_name = sqlc.narg(bound_identity_name), bound_identity_uid = sqlc.arg(bound_identity_uid),
    version = sqlc.arg(version), updated_at = sqlc.arg(updated_at) WHERE id = sqlc.arg(id);

-- name: ConnectionGrants :many
SELECT * FROM external_connection_grant WHERE connection_id = ANY(sqlc.arg(ids)::uuid[]) ORDER BY revision;

-- name: BoundClaims :many
SELECT id, bound_identity_name, bound_identity_uid FROM external_connection
WHERE bound_identity_uid IS NOT NULL ORDER BY id;

-- name: CreateEnrollment :one
INSERT INTO connection_enrollment (id, handle_hash, issuer, client_id, client_name, redirect_uri, code_challenge,
    upstream_url, expires_at, version)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 1)
ON CONFLICT DO NOTHING RETURNING id;

-- name: RevokeConnectionGrants :exec
UPDATE external_connection_grant SET status = $2, revoked_at = $3 WHERE connection_id = $1 AND status <> $2;

-- name: ClaimExchange :exec
UPDATE connection_enrollment SET exchange_claimed_at = $2 WHERE id = $1;

-- name: CreateConnection :exec
INSERT INTO external_connection (id, display_name, bound_identity_name, bound_identity_uid, binding_version, version,
    created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(display_name), sqlc.narg(bound_identity_name), sqlc.arg(bound_identity_uid), 0, 1, sqlc.arg(created_at), sqlc.arg(created_at));

-- name: CreateGrant :exec
INSERT INTO external_connection_grant (id, connection_id, revision, original_identity_name, original_identity_uid,
    issuer, client_id, status, created_at, activated_at)
VALUES (sqlc.arg(id), sqlc.arg(connection_id), sqlc.arg(revision), sqlc.narg(original_identity_name), sqlc.arg(original_identity_uid),
    sqlc.arg(issuer), sqlc.arg(client_id), sqlc.arg(status), sqlc.arg(created_at), sqlc.arg(activated_at));

-- name: ResolveGrant :one
SELECT g.status, g.issuer, g.client_id, g.connection_id, c.bound_identity_name, c.bound_identity_uid
FROM external_connection_grant g JOIN external_connection c ON c.id = g.connection_id
WHERE g.id = $1;

-- name: GrantConnection :one
SELECT connection_id FROM external_connection_grant WHERE id = $1;

-- name: RevokeGrant :exec
UPDATE external_connection_grant SET status = $2, revoked_at = $3 WHERE id = $1;

-- name: LockEnrollment :one
SELECT * FROM connection_enrollment WHERE id = $1 FOR UPDATE;

-- name: LockEnrollmentByHandle :one
SELECT * FROM connection_enrollment WHERE handle_hash = $1 FOR UPDATE;

-- name: SetOperator :exec
UPDATE connection_enrollment SET operator_issuer = $2, operator_subject = $3 WHERE id = $1;

-- name: ConnectionVersion :one
SELECT version FROM external_connection WHERE id = $1;

-- name: DecideEnrollment :exec
UPDATE connection_enrollment SET verdict = $2, version = version + 1, caller_identity_name = $3,
    caller_identity_uid = $4, display_name = $5, connection_id = $6, connection_version = $7
WHERE id = $1;
