-- name: HasIneligibleAdminBinding :one
SELECT EXISTS (
    SELECT 1 FROM policy_binding_set AS refs
    JOIN policy_binding AS binding ON binding.uid = refs.binding_uid
    LEFT JOIN identity AS subject ON subject.uid = binding.identity_uid AND subject.deleted_at IS NULL
    WHERE refs.set_uid = $1 AND (binding.all_identities OR subject.oidc_issuer IS NULL)
);
