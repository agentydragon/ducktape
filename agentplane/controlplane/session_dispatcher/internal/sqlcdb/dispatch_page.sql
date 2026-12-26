-- name: SessionAddressForCaller :one
SELECT session.sandbox_name, session.sandbox_uid::text AS sandbox_uid FROM session
WHERE session.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR (session.execution_identity_name, session.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])));

-- name: DispatchPage :many
SELECT position, command_id, COALESCE(operation_value, 0)::integer AS operation_value,
    COALESCE(state_value, 0)::integer AS state_value, reason, created_at, updated_at, version
FROM dispatch
WHERE session_id = sqlc.arg(session_id) AND sandbox_name = sqlc.arg(sandbox_name) AND sandbox_uid = sqlc.arg(sandbox_uid)::uuid
    AND (sqlc.arg(before)::bigint = 0 OR position < sqlc.arg(before)::bigint)
ORDER BY position DESC LIMIT sqlc.arg(row_limit);

-- name: BatchGetDispatches :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.sandbox_name)::text AS environment_name,
    COALESCE(d.receipt_uid, d.sandbox_uid)::text AS environment_uid, d.operation_value, d.state_value, d.reason,
    d.admission, d.delivery_blocker, d.wake_assessment, d.created_at, d.updated_at, d.command
FROM dispatch d
WHERE d.session_id = sqlc.arg(session_id) AND d.sandbox_name = sqlc.arg(sandbox_name) AND d.sandbox_uid = sqlc.arg(sandbox_uid)::uuid
    AND d.command_id = ANY(sqlc.arg(command_ids)::varchar[]);
