-- name: PolicyByName :one
SELECT kind, name, uid, revision, object, identity_uid, identity_owned FROM policy_object WHERE kind = $1 AND name = $2;

-- name: PolicyByUID :one
SELECT kind, name, uid, revision, object, identity_uid, identity_owned FROM policy_object WHERE kind = $1 AND uid = $2;

-- name: Policies :many
SELECT kind, name, uid, revision, object, identity_uid, identity_owned FROM policy_object WHERE kind = $1 ORDER BY name;

-- name: PolicyRevision :one
SELECT revision FROM policy_revision;

-- name: ExpiryLag :one
SELECT GREATEST(0, MAX(EXTRACT(EPOCH FROM
statement_timestamp() - binding_expires_at)))::float8
FROM policy_object WHERE kind = 'PolicyBinding';

-- name: LockIdentityRevision :exec
SELECT revision FROM identity_revision FOR UPDATE;

-- name: AdvancePolicy :one
UPDATE policy_revision SET revision = revision + 1 RETURNING revision;

-- name: LockIdentityUID :one
SELECT uid, name, description, revision FROM identity WHERE uid = $1 AND deleted_at IS NULL FOR UPDATE;

-- name: InsertPolicy :execrows
INSERT INTO policy_object (kind, name, uid, revision, object, identity_uid,
    identity_owned,binding_expires_at,binding_projection_supplied)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,true) ON CONFLICT DO NOTHING;

-- name: UpdatePolicy :execrows
UPDATE policy_object SET revision=$4, object=$5, identity_uid=$6,
identity_owned=$7, binding_expires_at=$8, binding_projection_supplied=true WHERE kind=$1 AND name=$2 AND uid=$3;

-- name: DeletePolicy :execrows
DELETE FROM policy_object WHERE kind=$1 AND name=$2 AND uid=$3;

-- name: CreatedPolicy :one
SELECT kind, name, uid, revision, object, identity_uid, identity_owned FROM policy_object
WHERE uid = (SELECT record_uid FROM policy_create_key k WHERE k.kind = $1 AND k.name = $2 AND k.caller = $3 AND k.key = $4);

-- name: PolicyKey :one
SELECT digest, record_uid FROM policy_create_key
WHERE kind = $1 AND name = $2 AND caller = $3 AND key = $4;

-- name: InsertPolicyKey :exec
INSERT INTO policy_create_key (kind, name, caller, key, digest, record_uid)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: OwnedPolicies :many
SELECT name FROM policy_object WHERE identity_uid = $1 AND NOT identity_owned ORDER BY name;

-- name: DeleteOwned :execrows
DELETE FROM policy_object WHERE identity_uid = $1 AND identity_owned;
