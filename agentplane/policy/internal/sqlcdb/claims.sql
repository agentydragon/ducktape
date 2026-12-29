-- name: Claims :many
SELECT (CASE WHEN owner_kind = 'sandbox' THEN 'environment' ELSE owner_kind END)::text AS owner_kind, claim_key
FROM identity_claim WHERE identity_uid = $1
ORDER BY owner_kind, claim_key LIMIT $2;

-- name: LockClaimOwner :one
SELECT name FROM identity WHERE uid = $1 AND deleted_at IS NULL FOR SHARE;

-- name: InsertClaim :exec
INSERT INTO identity_claim (identity_uid, owner_kind, claim_key, registered_at)
VALUES ($1, stored_claim_kind($2::text), $3, clock_timestamp()) ON CONFLICT DO NOTHING;

-- name: IdentityRevision :one
SELECT revision FROM identity_revision;

-- name: ClaimOwner :one
SELECT i.uid::text FROM identity AS i
JOIN identity_claim AS c ON c.identity_uid = i.uid
WHERE i.name = $1 AND i.deleted_at IS NULL AND c.owner_kind = stored_claim_kind($2::text) AND c.claim_key = $3;

-- name: DeleteClaim :exec
DELETE FROM identity_claim WHERE identity_uid = $1 AND owner_kind = stored_claim_kind($2::text) AND claim_key = $3;

-- name: Fence :one
SELECT clock_timestamp()::timestamptz;

-- name: DeleteStaleClaims :exec
DELETE FROM identity_claim AS c WHERE c.owner_kind = stored_claim_kind(sqlc.arg(owner_kind)::text) AND c.registered_at < sqlc.arg(registered_at)
AND NOT EXISTS (SELECT 1 FROM (SELECT unnest(sqlc.arg(uids)::uuid[]) AS uid,
    unnest(sqlc.arg(keys)::text[]) AS key) AS kept WHERE kept.uid = c.identity_uid AND kept.key = c.claim_key);
