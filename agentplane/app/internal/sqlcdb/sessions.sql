-- name: GetSession :one
SELECT id, expires_at, absolute_expires_at, pending_logins,
       operator_issuer, operator_subject, operator_username,
       access_token, access_token_expires_at, refresh_token
FROM operator_browser_session WHERE id = $1;

-- name: DeleteExpired :one
WITH candidate AS (
    SELECT b.id FROM operator_browser_session b WHERE b.id = $1 AND b.expires_at <= $2
    FOR UPDATE SKIP LOCKED
)
DELETE FROM operator_browser_session WHERE id IN (SELECT id FROM candidate) RETURNING id;

-- name: ExtendSession :execrows
WITH candidate AS (
    SELECT b.id FROM operator_browser_session b WHERE b.id = $1 AND b.expires_at < $2
    FOR UPDATE SKIP LOCKED
)
UPDATE operator_browser_session SET expires_at = $2
WHERE id IN (SELECT id FROM candidate);

-- name: InsertPending :exec
INSERT INTO operator_browser_session
(id, expires_at, absolute_expires_at, pending_logins) VALUES ($1, $2, $3, $4);

-- name: DeleteSession :execrows
DELETE FROM operator_browser_session WHERE id = $1;

-- name: InsertSession :exec
INSERT INTO operator_browser_session
(id, expires_at, absolute_expires_at, pending_logins, operator_issuer, operator_subject,
 operator_username, access_token, access_token_expires_at, refresh_token)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10);

-- name: PruneSessions :exec
DELETE FROM operator_browser_session WHERE expires_at <= $1;

-- name: LockSession :one
SELECT id, expires_at, absolute_expires_at, pending_logins,
       operator_issuer, operator_subject, operator_username,
       access_token, access_token_expires_at, refresh_token
FROM operator_browser_session WHERE id = $1 FOR UPDATE;

-- name: SetPendingLogins :exec
UPDATE operator_browser_session SET pending_logins = $2 WHERE id = $1;

-- name: SessionExpiry :one
SELECT expires_at FROM operator_browser_session WHERE id = $1;

-- name: RotateSession :exec
UPDATE operator_browser_session SET operator_issuer=$2, operator_subject=$3,
operator_username=$4, access_token=$5, access_token_expires_at=$6, refresh_token=$7 WHERE id=$1;
