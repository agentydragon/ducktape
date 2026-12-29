-- Drain writers that could have allocated lower versions before a watch checkpoints.
-- name: LockDispatchVersions :exec
LOCK TABLE dispatch_record IN SHARE MODE;

-- name: DispatchWatchFrontier :one
SELECT GREATEST(COALESCE((SELECT max(d.version) FROM dispatch_record d), 0), r.pruned_through)::bigint AS through, r.pruned_through
FROM dispatch_watch_retention r WHERE r.singleton;

-- name: DispatchPrunedThrough :one
SELECT pruned_through FROM dispatch_watch_retention WHERE singleton;

-- Retained Sessions supply the immutable owner and scope. The session and environment variants
-- differ only in their scope column.
-- name: DispatchChangesForSession :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.environment_name)::text AS environment_name,
    COALESCE(d.receipt_uid::text, d.environment_uid::text)::text AS environment_uid, COALESCE(d.operation_value, 0)::integer AS operation_value,
    COALESCE(d.state_value, 0)::integer AS state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment,
    d.created_at, d.updated_at, NULL::bytea AS command
FROM dispatch_record d JOIN session_record o ON o.session_id = d.session_id
    AND o.environment_name = d.environment_name AND o.environment_uid = d.environment_uid
WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    AND d.session_id = sqlc.arg(session_id)::text
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR o.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY d.version;

-- name: DispatchChangesForEnvironment :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.environment_name)::text AS environment_name,
    COALESCE(d.receipt_uid::text, d.environment_uid::text)::text AS environment_uid, COALESCE(d.operation_value, 0)::integer AS operation_value,
    COALESCE(d.state_value, 0)::integer AS state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment,
    d.created_at, d.updated_at, NULL::bytea AS command
FROM dispatch_record d JOIN session_record o ON o.session_id = d.session_id
    AND o.environment_name = d.environment_name AND o.environment_uid = d.environment_uid
WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    AND COALESCE(d.receipt_uid, o.environment_uid) = sqlc.arg(environment_uid)::uuid
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR o.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY d.version;
