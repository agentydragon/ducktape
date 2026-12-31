-- name: UpsertPolicySet :exec
INSERT INTO policy_set (uid, name, revision, generation, spec) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (uid) DO UPDATE SET name = EXCLUDED.name, revision = EXCLUDED.revision,
    generation = EXCLUDED.generation, spec = EXCLUDED.spec;

-- name: DeletePolicySet :exec
DELETE FROM policy_set WHERE uid = $1;

-- name: UpsertEgressCredential :exec
INSERT INTO egress_credential (uid, name, revision, generation, spec) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (uid) DO UPDATE SET name = EXCLUDED.name, revision = EXCLUDED.revision,
    generation = EXCLUDED.generation, spec = EXCLUDED.spec;

-- name: DeleteEgressCredential :exec
DELETE FROM egress_credential WHERE uid = $1;

-- name: UpsertPolicyBinding :exec
INSERT INTO policy_binding (uid, name, revision, generation, identity_uid, all_identities, identity_owned,
    expires_at, grant_idempotency_key, grant_request_digest)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (uid) DO UPDATE SET name = EXCLUDED.name, revision = EXCLUDED.revision,
    generation = EXCLUDED.generation, identity_uid = EXCLUDED.identity_uid,
    all_identities = EXCLUDED.all_identities, identity_owned = EXCLUDED.identity_owned,
    expires_at = EXCLUDED.expires_at, grant_idempotency_key = EXCLUDED.grant_idempotency_key,
    grant_request_digest = EXCLUDED.grant_request_digest;

-- name: DeletePolicyBinding :exec
DELETE FROM policy_binding WHERE uid = $1;

-- name: DeleteOwnedPolicyBindings :exec
DELETE FROM policy_binding WHERE identity_uid = $1 AND identity_owned;

-- name: ClearPolicyBindingSets :exec
DELETE FROM policy_binding_set WHERE binding_uid = $1;

-- name: InsertPolicyBindingSet :exec
INSERT INTO policy_binding_set (binding_uid, position, set_uid) VALUES ($1, $2, $3);

-- name: ClearPolicyBindingConditions :exec
DELETE FROM policy_binding_condition WHERE binding_uid = $1;

-- name: InsertPolicyBindingCondition :exec
INSERT INTO policy_binding_condition (binding_uid, type, status, reason, message, observed_generation,
    last_transition_time)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ClearPolicyTables :exec
TRUNCATE policy_binding_condition, policy_binding_set, policy_binding, policy_set, egress_credential;

-- name: PolicySetByName :one
SELECT * FROM policy_set WHERE name = $1;

-- name: PolicySetByUID :one
SELECT * FROM policy_set WHERE uid = $1;

-- name: ListPolicySets :many
SELECT * FROM policy_set ORDER BY name;

-- name: EgressCredentialByName :one
SELECT * FROM egress_credential WHERE name = $1;

-- name: EgressCredentialByUID :one
SELECT * FROM egress_credential WHERE uid = $1;

-- name: ListEgressCredentials :many
SELECT * FROM egress_credential ORDER BY name;

-- name: PolicyBindingByName :one
SELECT * FROM policy_binding WHERE name = $1;

-- name: PolicyBindingByUID :one
SELECT * FROM policy_binding WHERE uid = $1;

-- name: ListPolicyBindings :many
SELECT * FROM policy_binding ORDER BY name;

-- name: PolicyBindingSets :many
SELECT binding_uid, set_uid FROM policy_binding_set WHERE binding_uid = ANY(sqlc.arg(binding_uids)::uuid[])
ORDER BY binding_uid, position;

-- name: PolicyBindingConditions :many
SELECT * FROM policy_binding_condition WHERE binding_uid = ANY(sqlc.arg(binding_uids)::uuid[]) ORDER BY binding_uid, type;

-- name: BindingsNamingSet :many
SELECT name FROM policy_binding b WHERE EXISTS (SELECT FROM policy_binding_set s WHERE s.binding_uid = b.uid AND s.set_uid = $1)
ORDER BY name;

-- name: UnownedIdentityBindings :many
SELECT name FROM policy_binding WHERE identity_uid = $1 AND NOT identity_owned ORDER BY name;
