-- name: HasIneligibleAdminBinding :one
SELECT EXISTS (
    SELECT 1 FROM policy_binding_set AS refs
    JOIN policy_binding AS binding ON binding.uid = refs.binding_uid
    LEFT JOIN identity AS subject ON subject.uid = binding.identity_uid AND subject.deleted_at IS NULL
    WHERE refs.set_uid = $1 AND (binding.all_identities OR subject.oidc_issuer IS NULL)
);

-- name: ActiveOIDCIdentityPolicySets :many
SELECT s.* FROM policy_set AS s
WHERE EXISTS (
    SELECT 1 FROM policy_binding_set AS refs
    JOIN policy_binding AS binding ON binding.uid = refs.binding_uid
    JOIN identity AS subject ON subject.uid = binding.identity_uid
    WHERE refs.set_uid = s.uid AND subject.uid = $1 AND subject.deleted_at IS NULL
        AND subject.oidc_issuer IS NOT NULL AND NOT binding.all_identities
        AND (binding.expires_at IS NULL OR binding.expires_at > statement_timestamp())
);
