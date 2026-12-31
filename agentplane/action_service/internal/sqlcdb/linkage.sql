-- name: Linkages :many
SELECT linkage.server_id, linkage.scopes, (token.id IS NOT NULL)::boolean AS linked, token.expires_at, token.refresh_failure_action,
    token.refresh_failure_error, token.refresh_failure_count, token.refresh_retry_at
FROM mcp_server_linkage AS linkage
LEFT JOIN mcp_oauth_token_state AS token ON token.id = linkage.token_state_id
WHERE linkage.server_id = ANY($1::text[]);

-- name: SetScopes :exec
UPDATE mcp_server_linkage SET scopes = $2 WHERE server_id = $1;

-- name: DeleteToken :exec
DELETE FROM mcp_oauth_token_state WHERE server_id = $1;

-- name: PruneFlows :exec
DELETE FROM mcp_linkage_flow WHERE NOT (server_id = ANY($1::text[]));

-- name: PruneLinks :execrows
DELETE FROM mcp_server_linkage WHERE NOT (server_id = ANY($1::text[]));

-- name: PruneTokens :execrows
DELETE FROM mcp_oauth_token_state WHERE NOT (server_id = ANY($1::text[]));

-- name: AccessToken :one
SELECT token.access_token, token.expires_at, token.refresh_failure_action
FROM mcp_server_linkage AS linkage
JOIN mcp_oauth_token_state AS token ON token.id = linkage.token_state_id
WHERE linkage.server_id = $1;

-- name: TryLockSweep :one
SELECT pg_try_advisory_lock($1::bigint)::boolean AS locked;

-- name: UnlockSweep :exec
SELECT pg_advisory_unlock($1::bigint);

-- name: ClaimRefresh :one
-- UPDATE can evaluate SET before waiting for the row. Lock the due token first
-- so the wait cannot consume the claim while the provider request is still ahead.
WITH due AS MATERIALIZED (
    SELECT token.id, linkage.token_endpoint
    FROM mcp_server_linkage AS linkage
    JOIN mcp_oauth_token_state AS token ON token.id = linkage.token_state_id
    WHERE linkage.server_id = sqlc.arg(server_id)
        AND token.refresh_token <> ''
        AND token.expires_at <= clock_timestamp() + make_interval(secs => sqlc.arg(skew_seconds)::float8)
        AND (token.refresh_failure_action IS NULL OR token.refresh_failure_action = sqlc.arg(refresh_failure_action))
        AND (token.refresh_retry_at IS NULL OR token.refresh_retry_at <= clock_timestamp())
        AND (token.refresh_claim_expires_at IS NULL OR token.refresh_claim_expires_at <= clock_timestamp())
    FOR NO KEY UPDATE OF token
)
UPDATE mcp_oauth_token_state AS token SET refresh_claim_id = sqlc.arg(refresh_claim_id),
    refresh_claim_expires_at = clock_timestamp() + make_interval(secs => sqlc.arg(claim_seconds)::float8)
FROM due WHERE token.id = due.id
RETURNING token.refresh_claim_id, token.id, token.token_revision, token.refresh_token, due.token_endpoint;

-- name: SaveRefresh :execrows
UPDATE mcp_oauth_token_state SET access_token = sqlc.arg(access_token), refresh_token = COALESCE(sqlc.arg(next_token), refresh_token),
    expires_at = sqlc.arg(expires_at), token_revision = token_revision + 1, refresh_claim_id = NULL,
    refresh_claim_expires_at = NULL, refresh_failure_count = 0, refresh_failure_action = NULL,
    refresh_retry_at = NULL, refresh_failure_error = NULL
WHERE id = $1 AND refresh_claim_id = $2 AND token_revision = $3 AND refresh_token = sqlc.arg(previous_token);

-- name: LockFailureCount :one
SELECT refresh_failure_count FROM mcp_oauth_token_state WHERE id = $1 AND refresh_claim_id = $2 FOR UPDATE;

-- name: RecordFailure :exec
UPDATE mcp_oauth_token_state SET refresh_failure_count = $2, refresh_failure_action = $3,
    refresh_failure_error = $4, refresh_retry_at = $5, refresh_claim_id = NULL, refresh_claim_expires_at = NULL
WHERE id = $1;

-- name: InsertFlow :exec
INSERT INTO mcp_linkage_flow (id, server_id, state_hash, verifier, scopes, authorization_endpoint, token_endpoint,
    resource, expires_at, operator_issuer, operator_subject)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: LockFlow :one
SELECT id, server_id, verifier, scopes, token_endpoint, resource, expires_at, consumed_at
FROM mcp_linkage_flow WHERE state_hash = $1 FOR UPDATE;

-- name: ConsumeFlow :exec
UPDATE mcp_linkage_flow SET consumed_at = $2 WHERE id = $1;

-- name: SaveToken :one
INSERT INTO mcp_oauth_token_state (id, server_id, access_token, refresh_token, token_type, expires_at,
    token_revision, updated_at, refresh_failure_count)
VALUES ($1, $2, $3, $4, $5, $6, 1, $7, 0)
ON CONFLICT (server_id) DO UPDATE SET access_token = excluded.access_token,
    refresh_token = COALESCE(excluded.refresh_token, mcp_oauth_token_state.refresh_token),
    expires_at = excluded.expires_at,
    token_revision = mcp_oauth_token_state.token_revision + 1, refresh_claim_id = NULL,
    refresh_claim_expires_at = NULL, refresh_failure_count = 0, refresh_failure_action = NULL,
    refresh_retry_at = NULL, refresh_failure_error = NULL
RETURNING id;

-- name: SaveLink :exec
INSERT INTO mcp_server_linkage (server_id, server_url, revision, scopes, token_state_id, token_endpoint, resource)
VALUES ($1, $2, 1, $3, $4, $5, $6)
ON CONFLICT (server_id) DO UPDATE SET scopes = excluded.scopes, token_state_id = excluded.token_state_id,
    token_endpoint = excluded.token_endpoint, resource = excluded.resource;
