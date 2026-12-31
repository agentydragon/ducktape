-- name: InsertPolicySet :execrows
INSERT INTO policy_set (uid, name, revision, generation, spec) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING;

-- name: UpdatePolicySet :execrows
UPDATE policy_set SET revision = $3, generation = $4, spec = $5 WHERE uid = $1 AND name = $2;

-- name: DeletePolicySet :execrows
DELETE FROM policy_set WHERE uid = $1 AND name = $2;

-- name: InsertEgressCredential :execrows
INSERT INTO egress_credential (uid, name, revision, generation, spec) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING;

-- name: UpdateEgressCredential :execrows
UPDATE egress_credential SET revision = $3, generation = $4, spec = $5 WHERE uid = $1 AND name = $2;

-- name: DeleteEgressCredential :execrows
DELETE FROM egress_credential WHERE uid = $1 AND name = $2;

-- name: InsertPolicyBinding :execrows
INSERT INTO policy_binding (uid, name, revision, generation, identity_uid, all_identities, identity_owned,
    expires_at, grant_idempotency_key, grant_request_digest)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT DO NOTHING;

-- name: UpdatePolicyBinding :execrows
UPDATE policy_binding SET revision = $3, generation = $4, identity_uid = $5, all_identities = $6,
    identity_owned = $7, expires_at = $8, grant_idempotency_key = $9, grant_request_digest = $10
WHERE uid = $1 AND name = $2;

-- name: DeletePolicyBinding :execrows
DELETE FROM policy_binding WHERE uid = $1 AND name = $2;

-- name: DeleteOwnedPolicyBindings :execrows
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

-- name: ListLiveIdentityBindings :many
SELECT * FROM policy_binding
WHERE identity_uid = sqlc.arg(identity_uid)::uuid AND name > sqlc.arg(after_name)
    AND (expires_at IS NULL OR expires_at > statement_timestamp())
ORDER BY name LIMIT sqlc.arg(page_limit);

-- name: BindingSetNames :many
SELECT DISTINCT s.uid, s.name FROM policy_binding_set AS refs
JOIN policy_set AS s ON s.uid = refs.set_uid
WHERE refs.binding_uid = ANY(sqlc.arg(binding_uids)::uuid[]);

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
