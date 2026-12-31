-- name: PolicySetIdentitiesByNames :many
SELECT name, uid FROM policy_set WHERE name = ANY(sqlc.arg(names)::text[]);

-- name: PolicyRevision :one
SELECT revision FROM policy_revision;

-- name: ExpiryLag :one
SELECT GREATEST(0, MAX(EXTRACT(EPOCH FROM
statement_timestamp() - expires_at)))::float8
FROM policy_binding;

-- name: LockIdentityRevision :exec
SELECT revision FROM identity_revision FOR UPDATE;

-- name: AdvancePolicy :one
UPDATE policy_revision SET revision = revision + 1 RETURNING revision;

-- name: PolicyKey :one
SELECT digest, record_uid FROM policy_create_key
WHERE kind = $1 AND name = $2 AND caller = $3 AND key = $4;

-- name: InsertPolicyKey :exec
INSERT INTO policy_create_key (kind, name, caller, key, digest, record_uid)
VALUES ($1, $2, $3, $4, $5, $6);
