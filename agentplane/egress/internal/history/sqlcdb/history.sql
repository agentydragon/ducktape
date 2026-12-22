-- name: AppendDecision :exec
INSERT INTO egress_decision (
    event_id, decided_at, producer_id, subject_namespace, subject_name,
    source_pod_uid, connection_id, phase, method, host,
    port, outcome, reason, binding, policy,
    rule, substituted, address, impersonated_namespace, impersonated_name,
    subject_identity, subject_identity_uid
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
ON CONFLICT (event_id) DO NOTHING;

-- Parallel arrays share the record index. varchar[] and bigint[] map to
-- nullable elements; empty strings and zero are distinct from NULL.
-- name: AppendDecisions :exec
INSERT INTO egress_decision (
    event_id, decided_at, producer_id, subject_namespace, subject_name,
    source_pod_uid, connection_id, phase, method, host,
    port, outcome, reason, binding, policy,
    rule, substituted, address, impersonated_namespace, impersonated_name,
    subject_identity, subject_identity_uid
)
SELECT
    unnest(sqlc.arg(event_id)::uuid[]),
    unnest(sqlc.arg(decided_at)::timestamptz[]),
    unnest(sqlc.arg(producer_id)::uuid[]),
    unnest(sqlc.arg(subject_namespace)::varchar[]),
    unnest(sqlc.arg(subject_name)::varchar[]),
    unnest(sqlc.arg(source_pod_uid)::varchar[]),
    unnest(sqlc.arg(connection_id)::text[]),
    unnest(sqlc.arg(phase)::text[]),
    unnest(sqlc.arg(method)::text[]),
    unnest(sqlc.arg(host)::text[]),
    unnest(sqlc.arg(port)::int4[]),
    unnest(sqlc.arg(outcome)::text[]),
    unnest(sqlc.arg(reason)::varchar[]),
    unnest(sqlc.arg(binding)::varchar[]),
    unnest(sqlc.arg(policy)::varchar[]),
    unnest(sqlc.arg(rule)::bigint[]),
    unnest(sqlc.arg(substituted)::bool[]),
    unnest(sqlc.arg(address)::varchar[])::inet,
    unnest(sqlc.arg(impersonated_namespace)::varchar[]),
    unnest(sqlc.arg(impersonated_name)::varchar[]),
    unnest(sqlc.arg(subject_identity)::varchar[]),
    unnest(sqlc.arg(subject_identity_uid)::varchar[])
ON CONFLICT (event_id) DO NOTHING;

-- name: DeleteProbe :exec
DELETE FROM egress_decision WHERE event_id = $1;

-- name: SyncCommit :exec
SET LOCAL synchronous_commit = on;

-- name: DecisionsByID :many
SELECT * FROM egress_decision WHERE event_id = ANY(sqlc.arg(ids)::uuid[]);

-- name: Readable :one
SELECT EXISTS (SELECT 1 FROM egress_decision WHERE decided_at >= $1);

-- name: Cleanup :exec
DELETE FROM egress_decision WHERE event_id IN (
    SELECT old.event_id FROM egress_decision old WHERE old.decided_at < $1
    ORDER BY old.decided_at, old.event_id LIMIT sqlc.arg(batch_size)::int FOR UPDATE SKIP LOCKED
);

-- name: RecentAnonymous :many
SELECT * FROM egress_decision
WHERE subject_namespace IS NULL AND subject_name IS NULL AND subject_identity IS NULL
    AND decided_at >= sqlc.arg(since)::timestamptz
ORDER BY decided_at DESC, event_id DESC
LIMIT sqlc.arg(capacity)::int;

-- name: RecentAccount :many
SELECT * FROM egress_decision
WHERE subject_namespace = $1 AND subject_name = $2
    AND decided_at >= sqlc.arg(since)::timestamptz
ORDER BY decided_at DESC, event_id DESC
LIMIT sqlc.arg(capacity)::int;

-- name: RecentIdentity :many
SELECT * FROM egress_decision
WHERE subject_identity_uid = $1 AND (sqlc.arg(name)::text = '' OR subject_identity = sqlc.arg(name))
    AND decided_at >= sqlc.arg(since)::timestamptz
ORDER BY decided_at DESC, event_id DESC
LIMIT sqlc.arg(capacity)::int;
