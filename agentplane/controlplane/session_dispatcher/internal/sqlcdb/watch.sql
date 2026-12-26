-- Drain writers that could have allocated lower versions before a watch checkpoints.
-- name: LockDispatchVersions :exec
LOCK TABLE dispatch IN SHARE MODE;

-- name: DispatchWatchFrontier :one
SELECT GREATEST(COALESCE((SELECT max(d.version) FROM dispatch d), 0), r.pruned_through)::bigint AS through, r.pruned_through
FROM dispatch_watch_retention r WHERE r.singleton;

-- name: DispatchPrunedThrough :one
SELECT pruned_through FROM dispatch_watch_retention WHERE singleton;

-- Retained Sessions supply the immutable owner and scope. The session and environment variants
-- differ only in their scope column.
-- name: DispatchChangesForSession :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.sandbox_name)::text AS environment_name,
    COALESCE(d.receipt_uid::text, d.sandbox_uid::text)::text AS environment_uid, COALESCE(d.operation_value, 0)::integer AS operation_value,
    COALESCE(d.state_value, 0)::integer AS state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment,
    d.created_at, d.updated_at, NULL::bytea AS command
FROM dispatch d JOIN session o ON o.session_id = d.session_id
    AND o.sandbox_name = d.sandbox_name AND o.sandbox_uid = d.sandbox_uid
WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    AND d.session_id = sqlc.arg(session_id)::text
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])))
ORDER BY d.version;

-- name: DispatchChangesForEnvironment :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.sandbox_name)::text AS environment_name,
    COALESCE(d.receipt_uid::text, d.sandbox_uid::text)::text AS environment_uid, COALESCE(d.operation_value, 0)::integer AS operation_value,
    COALESCE(d.state_value, 0)::integer AS state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment,
    d.created_at, d.updated_at, NULL::bytea AS command
FROM dispatch d JOIN session o ON o.session_id = d.session_id
    AND o.sandbox_name = d.sandbox_name AND o.sandbox_uid = d.sandbox_uid
WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    AND COALESCE(d.receipt_uid, o.sandbox_uid) = sqlc.arg(environment_uid)::uuid
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])))
ORDER BY d.version;
