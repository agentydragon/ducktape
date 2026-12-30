-- Drain writers that could have allocated lower versions before a watch checkpoints.
-- name: LockDispatchVersions :exec
LOCK TABLE dispatch_record IN SHARE MODE;

-- CLEANUP(added 2026-12-30): Drop the unread dispatch_watch_retention table in a migration once
--   staging runs a Dispatcher image built with this query (the previous image still reads the table).
-- name: DispatchWatchFrontier :one
SELECT COALESCE(max(version), 0)::bigint AS through FROM dispatch_record;

-- Retained Sessions supply the immutable owner and scope. The session and environment variants
-- differ only in their scope column.
-- name: DispatchChangesForSession :many
SELECT d.version, d.command_id, d.session_id,
    COALESCE(d.receipt_uid::text, d.environment_uid::text)::text AS environment_uid, COALESCE(d.operation_value, 0)::integer AS operation_value,
    COALESCE(d.state_value, 0)::integer AS state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment,
    d.created_at, d.updated_at, NULL::bytea AS command
FROM dispatch_record d JOIN session_record o ON o.session_id = d.session_id AND o.environment_uid = d.environment_uid
WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    AND d.session_id = sqlc.arg(session_id)::text
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR o.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY d.version;

-- name: DispatchChangesForEnvironment :many
SELECT d.version, d.command_id, d.session_id,
    COALESCE(d.receipt_uid::text, d.environment_uid::text)::text AS environment_uid, COALESCE(d.operation_value, 0)::integer AS operation_value,
    COALESCE(d.state_value, 0)::integer AS state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment,
    d.created_at, d.updated_at, NULL::bytea AS command
FROM dispatch_record d JOIN session_record o ON o.session_id = d.session_id AND o.environment_uid = d.environment_uid
WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    AND COALESCE(d.receipt_uid, o.environment_uid) = sqlc.arg(environment_uid)::uuid
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR o.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY d.version;
