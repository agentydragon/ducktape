-- name: ListProviderSubscriptions :many
SELECT w.subscription_id::text AS subscription_id, w.source_spec, w.created_at, w.expires_at, (w.accepted IS TRUE)::bool AS accepted,
    s.execution_identity_uid
FROM mailbox_subscription w JOIN session_record s ON s.session_id = w.session_id
WHERE w.provider = sqlc.arg(provider) AND w.provider_spiffe_id = sqlc.arg(provider_spiffe_id)
    AND (sqlc.narg(after)::uuid IS NULL OR w.subscription_id > sqlc.narg(after)::uuid)
    AND w.cancelled_at IS NULL AND w.accepted IS NOT FALSE AND w.expires_at > statement_timestamp()
    AND s.closed_at IS NULL
ORDER BY w.subscription_id LIMIT sqlc.arg(row_limit);

-- name: ProviderSubscriptionSessions :one
SELECT ARRAY(SELECT DISTINCT w.session_id::text FROM mailbox_subscription w
    WHERE w.provider = sqlc.arg(provider) AND w.provider_spiffe_id = sqlc.arg(provider_spiffe_id)
        AND w.subscription_id = ANY(sqlc.arg(subscription_ids)::uuid[])
    ORDER BY 1)::text[] AS session_ids;

-- name: LockProviderMatches :many
SELECT w.subscription_id::text AS subscription_id
FROM mailbox_subscription w
WHERE w.provider = sqlc.arg(provider) AND w.provider_spiffe_id = sqlc.arg(provider_spiffe_id)
    AND w.subscription_id = ANY(sqlc.arg(subscription_ids)::uuid[])
    AND w.session_id = ANY(sqlc.arg(session_ids)::varchar[])
ORDER BY w.session_id, w.subscription_id
FOR UPDATE OF w;

-- name: ProviderMatches :many
-- Start a new statement so the eligibility timestamp follows every lock wait.
SELECT w.subscription_id::text AS subscription_id, w.session_id, (w.cancelled_at IS NOT NULL)::bool AS cancelled,
    (w.expires_at <= statement_timestamp())::bool AS expired, w.accepted, w.decision_cursor, d.cursor,
    COALESCE(w.subscription_id::text = ANY(d.subscription_ids), false)::bool AS delivered
FROM mailbox_subscription w LEFT JOIN mailbox_delivery d ON d.session_id = w.session_id
    AND d.kind = sqlc.arg(kind) AND d.provider = w.provider AND d.source_event_key = sqlc.arg(source_event_key)::text
WHERE w.subscription_id = ANY(sqlc.arg(locked_ids)::uuid[]);

-- name: LockActiveProviderSubscription :one
SELECT session_id FROM mailbox_subscription
WHERE subscription_id = $1 AND provider_spiffe_id = $2 AND accepted AND cancelled_at IS NULL AND expires_at > statement_timestamp()
FOR SHARE;

-- Health changes must not invalidate the owner's optimistic renewal version.
-- name: UpsertProviderStatus :execrows
INSERT INTO subscription_provider_status AS p (subscription_id, provider_spiffe_id, diagnostics) VALUES ($1, $2, $3)
ON CONFLICT (subscription_id) DO UPDATE SET diagnostics = excluded.diagnostics, provider_spiffe_id = excluded.provider_spiffe_id
WHERE (p.diagnostics, p.provider_spiffe_id) IS DISTINCT FROM (excluded.diagnostics, excluded.provider_spiffe_id);

-- name: ProviderStatusesForCaller :many
SELECT p.diagnostics FROM subscription_provider_status p
JOIN mailbox_subscription w ON w.subscription_id = p.subscription_id AND w.provider_spiffe_id = p.provider_spiffe_id
JOIN session_record s ON s.session_id = w.session_id
WHERE w.session_id = sqlc.arg(session_id) AND w.accepted AND w.cancelled_at IS NULL AND w.expires_at > statement_timestamp()
    AND (sqlc.arg(privileged)::bool OR s.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY p.subscription_id;
