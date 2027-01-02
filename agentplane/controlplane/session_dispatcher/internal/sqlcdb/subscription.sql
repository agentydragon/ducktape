-- name: SessionExecutionIdentityUID :one
SELECT execution_identity_uid FROM session_record WHERE session_id = $1;

-- name: SubscriptionQuotaUsage :one
SELECT count(*) FILTER (WHERE w.session_id = sqlc.arg(session_id)) AS this_session,
    count(DISTINCT w.session_id) FILTER (WHERE w.session_id <> sqlc.arg(session_id)) AS other_sessions
FROM mailbox_subscription w JOIN session_record s ON s.session_id = w.session_id
WHERE s.execution_identity_uid = sqlc.arg(owner_uid)::uuid AND w.subscription_id <> sqlc.arg(exclude)::uuid
    AND w.cancelled_at IS NULL AND w.accepted IS NOT FALSE AND w.expires_at > statement_timestamp();

-- name: SubscriptionByKey :one
SELECT * FROM mailbox_subscription WHERE session_id = sqlc.arg(session_id) AND creation_key = sqlc.arg(creation_key)::text;

-- name: InsertSubscription :one
INSERT INTO mailbox_subscription (session_id, provider, provider_spiffe_id, source_spec, expires_at, creation_key, lifetime_days)
VALUES (sqlc.arg(session_id), sqlc.arg(provider), sqlc.arg(provider_spiffe_id), sqlc.arg(source_spec),
    statement_timestamp() + sqlc.arg(lifetime_days)::integer * interval '24 hours', sqlc.arg(creation_key)::text, sqlc.arg(lifetime_days)::integer)
RETURNING *;

-- name: GetSubscriptionForCaller :one
SELECT sqlc.embed(w), p.diagnostics FROM mailbox_subscription w JOIN session_record s ON s.session_id = w.session_id
LEFT JOIN subscription_provider_status p ON p.subscription_id = w.subscription_id AND p.provider_spiffe_id = w.provider_spiffe_id
    AND w.accepted AND w.cancelled_at IS NULL AND w.expires_at > statement_timestamp()
WHERE w.session_id = sqlc.arg(session_id) AND w.subscription_id = sqlc.arg(subscription_id)::uuid
    AND (sqlc.arg(privileged)::bool OR s.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]));

-- name: ListSubscriptionsForCaller :many
SELECT sqlc.embed(w) FROM mailbox_subscription w JOIN session_record s ON s.session_id = w.session_id
WHERE w.session_id = sqlc.arg(session_id) AND w.revision > sqlc.arg(after)
    AND (sqlc.arg(privileged)::bool OR s.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY w.revision LIMIT 128;

-- name: LockSubscription :one
SELECT * FROM mailbox_subscription WHERE session_id = $1 AND subscription_id = $2 FOR UPDATE;

-- name: CancelSubscription :one
UPDATE mailbox_subscription SET cancelled_at = statement_timestamp() WHERE subscription_id = $1 RETURNING *;

-- name: RenewSubscription :one
UPDATE mailbox_subscription SET expires_at = statement_timestamp() + sqlc.arg(lifetime_days)::integer * interval '24 hours'
WHERE subscription_id = sqlc.arg(subscription_id) RETURNING *;

-- name: ProviderSubscriptionSession :one
SELECT session_id, provider FROM mailbox_subscription WHERE subscription_id = $1 AND provider_spiffe_id = $2;

-- name: LockSubscriptionDecision :one
SELECT decision_cursor, (cancelled_at IS NULL AND expires_at > statement_timestamp())::bool AS active
FROM mailbox_subscription WHERE subscription_id = $1 AND session_id = $2 AND provider_spiffe_id = $3
FOR UPDATE;

-- name: RecordSubscriptionDecision :exec
UPDATE mailbox_subscription SET accepted = sqlc.arg(accepted)::bool, decision_cursor = sqlc.arg(decision_cursor)::bigint
WHERE subscription_id = sqlc.arg(subscription_id);

-- name: CancelSessionSubscriptions :many
WITH ended AS (
    UPDATE mailbox_subscription SET cancelled_at = statement_timestamp()
    WHERE session_id = $1 AND cancelled_at IS NULL AND accepted IS NOT FALSE AND expires_at > statement_timestamp()
    RETURNING subscription_id, source_spec
)
SELECT ended.subscription_id::text AS subscription_id, ended.source_spec FROM ended ORDER BY ended.subscription_id;

-- name: InsertSessionSubscription :exec
INSERT INTO session_subscription (subscription_id, watched_session_id) VALUES ($1, $2);

-- Subscribe to both invalidations before reading. As with WatchSessions the
-- committed version identifies a current row, not a log of transitions.
-- name: SessionSubscriptionsDue :many
SELECT w.subscription_id, w.session_id
FROM session_subscription p JOIN mailbox_subscription w USING (subscription_id)
JOIN session_record target ON target.session_id = p.watched_session_id
WHERE w.provider = 'sessions' AND w.provider_spiffe_id = sqlc.arg(principal)
    AND w.cancelled_at IS NULL AND w.accepted IS NOT FALSE AND w.expires_at > statement_timestamp()
    AND target.version > p.observed_version AND w.subscription_id > sqlc.arg(after_id)::uuid
ORDER BY w.subscription_id LIMIT sqlc.arg(row_limit);

-- name: LockSessionSubscription :one
SELECT w.accepted, w.source_spec, p.watched_session_id, p.observed_version, p.observed_status,
       p.last_observed_turn_id, recipient.execution_identity_uid
FROM session_subscription p JOIN mailbox_subscription w USING (subscription_id)
JOIN session_record recipient ON recipient.session_id = w.session_id
WHERE w.provider = 'sessions' AND w.provider_spiffe_id = sqlc.arg(principal)
    AND w.subscription_id = sqlc.arg(subscription_id) AND w.session_id = sqlc.arg(session_id)
    AND w.cancelled_at IS NULL AND w.accepted IS NOT FALSE AND w.expires_at > statement_timestamp()
FOR UPDATE OF w, p;

-- name: ObserveSessionSubscription :exec
UPDATE session_subscription
SET observed_version = sqlc.arg(observed_version), observed_status = sqlc.arg(observed_status),
    last_observed_turn_id = sqlc.narg(last_observed_turn_id)
WHERE subscription_id = sqlc.arg(subscription_id);
