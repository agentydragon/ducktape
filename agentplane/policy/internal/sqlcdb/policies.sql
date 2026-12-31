-- name: PolicySetIdentitiesByNames :many
SELECT name, uid FROM policy_set WHERE name = ANY(sqlc.arg(names)::text[]);

-- name: PolicyObjects :many
-- Only migrations 50, 51 and 53 read policy_object.
SELECT kind, name, uid, revision, identity_uid, identity_owned, record FROM policy_object WHERE kind = $1 ORDER BY name;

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

-- name: LockIdentityUID :one
SELECT uid, name, description, revision FROM identity WHERE uid = $1 AND deleted_at IS NULL FOR UPDATE;

-- name: InsertPolicy :execrows
INSERT INTO policy_object (kind, name, uid, revision, identity_uid,
    identity_owned,binding_expires_at,record)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING;

-- name: UpdatePolicy :execrows
UPDATE policy_object SET revision=$4, identity_uid=$5,
identity_owned=$6, binding_expires_at=$7, record=$8 WHERE kind=$1 AND name=$2 AND uid=$3;

-- name: DeletePolicy :execrows
DELETE FROM policy_object WHERE kind=$1 AND name=$2 AND uid=$3;

-- name: PolicyKey :one
SELECT digest, record_uid FROM policy_create_key
WHERE kind = $1 AND name = $2 AND caller = $3 AND key = $4;

-- name: InsertPolicyKey :exec
INSERT INTO policy_create_key (kind, name, caller, key, digest, record_uid)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: DeleteOwned :execrows
DELETE FROM policy_object WHERE identity_uid = $1 AND identity_owned;
