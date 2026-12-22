-- name: ClientMetadata :one
SELECT metadata FROM oauth_registered_client WHERE client_id = $1;

-- name: RegisterClient :exec
INSERT INTO oauth_registered_client (client_id, metadata) VALUES ($1, $2);

-- name: CreateAuthorization :exec
INSERT INTO oauth_authorization (id, client_id, redirect_uri, code_challenge, state, expires_at,
    upstream_state_hash, upstream_verifier)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: PendingAuthorization :one
SELECT id, redirect_uri, state, expires_at, upstream_verifier FROM oauth_authorization
WHERE upstream_state_hash = $1 AND code_hash IS NULL;

-- name: IssueCode :execrows
UPDATE oauth_authorization SET code_hash = $2, signed_in_at = $3, upstream_expires_at = $4,
    upstream_refresh_token = $5
WHERE id = $1 AND code_hash IS NULL;

-- name: LockCode :one
SELECT id, client_id, redirect_uri, code_challenge, signed_in_at, upstream_expires_at, upstream_refresh_token,
    exchanged_at
FROM oauth_authorization WHERE code_hash = $1 FOR UPDATE;

-- name: MarkExchanged :exec
UPDATE oauth_authorization SET exchanged_at = $2 WHERE id = $1;

-- name: LockRefresh :one
SELECT a.id, a.client_id, t.expires_at, t.rotated_at, a.upstream_refresh_token
FROM oauth_token t JOIN oauth_authorization a ON a.id = t.authorization_id
WHERE t.token_hash = $1 AND t.kind = 'refresh'
FOR UPDATE;

-- name: UpdateUpstream :exec
UPDATE oauth_authorization SET upstream_expires_at = $2, upstream_refresh_token = $3 WHERE id = $1;

-- name: MarkRotated :exec
UPDATE oauth_token SET rotated_at = $2 WHERE token_hash = $1;

-- name: CreateToken :exec
INSERT INTO oauth_token (token_hash, authorization_id, kind, expires_at) VALUES ($1, $2, $3, $4);

-- name: TokenOwner :one
SELECT a.id, a.client_id FROM oauth_token t JOIN oauth_authorization a ON a.id = t.authorization_id
WHERE t.token_hash = $1;

-- name: AccessToken :one
SELECT a.id, a.client_id, t.expires_at FROM oauth_token t JOIN oauth_authorization a ON a.id = t.authorization_id
WHERE t.token_hash = $1 AND t.kind = 'access';
