-- Drains writers that could have allocated lower versions before a watch checkpoints.
-- name: LockDispatchVersions :exec
LOCK TABLE dispatch, dispatch_tombstone IN SHARE MODE;

-- name: DispatchWatchFrontier :one
SELECT GREATEST(COALESCE((SELECT max(d.version) FROM dispatch d), 0), COALESCE((SELECT max(t.version) FROM dispatch_tombstone t), 0),
    r.pruned_through)::bigint AS through, r.pruned_through
FROM dispatch_watch_retention r WHERE r.singleton;

-- name: DispatchPrunedThrough :one
SELECT pruned_through FROM dispatch_watch_retention WHERE singleton;

-- Retained Sessions supply the same immutable owner and scope for both sources. Tombstones store and
-- return no Sandbox address. The session and environment variants differ only in their scope column.
-- name: DispatchChangesForSession :many
SELECT c.version, c.command_id, c.session_id, COALESCE(c.receipt_name, c.sandbox_name)::text AS environment_name,
    COALESCE(c.receipt_uid::text, c.sandbox_uid)::text AS environment_uid, COALESCE(c.operation_value, 0)::integer AS operation_value,
    COALESCE(c.state_value, 0)::integer AS state_value, c.reason, c.admission, c.delivery_blocker, c.wake_assessment,
    c.created_at, c.updated_at, NULL::bytea AS command, c.deleted
FROM (
    SELECT d.version, d.command_id, d.session_id, d.sandbox_name, d.sandbox_uid::text AS sandbox_uid, d.receipt_name, d.receipt_uid,
        d.operation_value, d.state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment, d.created_at, d.updated_at,
        false AS deleted
    FROM dispatch d WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    UNION ALL
    SELECT t.version, t.command_id, t.session_id, ''::varchar, ''::text, NULL::varchar, NULL::uuid, t.operation_value, t.state_value,
        t.reason, t.admission, t.delivery_blocker, t.wake_assessment, t.created_at, t.updated_at, true
    FROM dispatch_tombstone t WHERE t.version > sqlc.arg(after)::bigint AND t.version <= sqlc.arg(through)::bigint
) c JOIN session o ON o.session_id = c.session_id
    AND (c.deleted OR (o.sandbox_name = c.sandbox_name AND o.sandbox_uid::text = c.sandbox_uid))
WHERE c.session_id = sqlc.arg(session_id)::text
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR c.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])))
ORDER BY c.version;

-- name: DispatchChangesForEnvironment :many
SELECT c.version, c.command_id, c.session_id, COALESCE(c.receipt_name, c.sandbox_name)::text AS environment_name,
    COALESCE(c.receipt_uid::text, c.sandbox_uid)::text AS environment_uid, COALESCE(c.operation_value, 0)::integer AS operation_value,
    COALESCE(c.state_value, 0)::integer AS state_value, c.reason, c.admission, c.delivery_blocker, c.wake_assessment,
    c.created_at, c.updated_at, NULL::bytea AS command, c.deleted
FROM (
    SELECT d.version, d.command_id, d.session_id, d.sandbox_name, d.sandbox_uid::text AS sandbox_uid, d.receipt_name, d.receipt_uid,
        d.operation_value, d.state_value, d.reason, d.admission, d.delivery_blocker, d.wake_assessment, d.created_at, d.updated_at,
        false AS deleted
    FROM dispatch d WHERE d.version > sqlc.arg(after)::bigint AND d.version <= sqlc.arg(through)::bigint
    UNION ALL
    SELECT t.version, t.command_id, t.session_id, ''::varchar, ''::text, NULL::varchar, NULL::uuid, t.operation_value, t.state_value,
        t.reason, t.admission, t.delivery_blocker, t.wake_assessment, t.created_at, t.updated_at, true
    FROM dispatch_tombstone t WHERE t.version > sqlc.arg(after)::bigint AND t.version <= sqlc.arg(through)::bigint
) c JOIN session o ON o.session_id = c.session_id
    AND (c.deleted OR (o.sandbox_name = c.sandbox_name AND o.sandbox_uid::text = c.sandbox_uid))
WHERE COALESCE(c.receipt_uid, o.sandbox_uid) = sqlc.arg(environment_uid)::uuid
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR c.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])))
ORDER BY c.version;
