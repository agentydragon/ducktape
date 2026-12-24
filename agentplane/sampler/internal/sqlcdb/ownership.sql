-- name: CountAccountSessions :one
SELECT count(*) FROM sampler_session WHERE account_uid = sqlc.arg(account_uid)::text;

-- name: AssignSessionsService :execrows
UPDATE sampler_session SET account_uid = '', service_spiffe_id = sqlc.arg(service_spiffe_id)::text
WHERE account_uid = sqlc.arg(account_uid)::text AND id = ANY(sqlc.arg(session_ids)::text[]);

-- name: RestoreAccountOwner :execrows
UPDATE sampler_session SET account_uid = sqlc.arg(account_uid)::text, service_spiffe_id = NULL
WHERE service_spiffe_id = sqlc.arg(service_spiffe_id)::text AND id = ANY(sqlc.arg(session_ids)::text[]);

-- name: AccountSessionIDs :many
SELECT id FROM sampler_session WHERE account_uid = sqlc.arg(account_uid)::text ORDER BY id;

-- name: LockSessionsForOwnershipCutover :exec
LOCK TABLE sampler_session IN SHARE ROW EXCLUSIVE MODE;

-- name: ManifestOwners :one
SELECT count(*) AS found,
    count(*) FILTER (WHERE account_uid = sqlc.arg(account_uid)::text) AS account,
    count(*) FILTER (WHERE service_spiffe_id = sqlc.arg(service_spiffe_id)::text) AS sessions_service
FROM sampler_session WHERE id = ANY(sqlc.arg(session_ids)::text[]);
