-- name: Endpoints :many
SELECT endpoint FROM action_push_subscription ORDER BY endpoint;

-- name: TryLockEndpoint :one
SELECT pg_try_advisory_lock(sqlc.arg(class)::int, hashtext(sqlc.arg(endpoint)::text))::boolean AS locked;

-- name: UnlockEndpoint :exec
SELECT pg_advisory_unlock(sqlc.arg(class)::int, hashtext(sqlc.arg(endpoint)::text));

-- name: Subscription :one
SELECT endpoint, p256dh, auth FROM action_push_subscription WHERE endpoint = $1;

-- name: ShownRequests :many
SELECT request_id FROM action_push_delivery WHERE endpoint = $1 AND kind = $2;

-- name: LockSubscription :one
SELECT endpoint FROM action_push_subscription WHERE endpoint = $1 AND p256dh = $2 AND auth = $3 FOR SHARE;

-- name: SaveDeliveries :exec
INSERT INTO action_push_delivery (request_id, endpoint, kind)
SELECT unnest(sqlc.arg(ids)::uuid[]), sqlc.arg(endpoint)::text, unnest(sqlc.arg(kinds)::text[])
ON CONFLICT (request_id, endpoint) DO UPDATE SET kind = EXCLUDED.kind;

-- name: DeleteGone :exec
WITH deleted AS (
    DELETE FROM action_push_subscription
    WHERE endpoint = sqlc.arg(endpoint) AND p256dh = sqlc.arg(p256dh) AND auth = sqlc.arg(auth)
    RETURNING endpoint
)
SELECT pg_notify(sqlc.arg(channel)::text, '') FROM deleted;

-- name: SaveSubscription :execrows
INSERT INTO action_push_subscription
    (endpoint, p256dh, auth, user_agent, created_at, operator_issuer, operator_subject)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (endpoint) DO UPDATE
SET p256dh = EXCLUDED.p256dh, auth = EXCLUDED.auth, user_agent = EXCLUDED.user_agent
WHERE action_push_subscription.operator_issuer = EXCLUDED.operator_issuer
    AND action_push_subscription.operator_subject = EXCLUDED.operator_subject;

-- name: Subscriptions :many
SELECT endpoint, user_agent, created_at FROM action_push_subscription
WHERE operator_issuer = $1 AND operator_subject = $2 ORDER BY created_at, endpoint;

-- name: DeleteSubscription :execrows
DELETE FROM action_push_subscription
WHERE endpoint = $1 AND operator_issuer = $2 AND operator_subject = $3;
