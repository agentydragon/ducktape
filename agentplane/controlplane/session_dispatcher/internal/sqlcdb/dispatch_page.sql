-- name: SessionAddressForCaller :one
SELECT session_record.environment_name, session_record.environment_uid::text AS environment_uid FROM session_record
WHERE session_record.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR session_record.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]));

-- name: DispatchPage :many
SELECT position, command_id, COALESCE(operation_value, 0)::integer AS operation_value,
    COALESCE(state_value, 0)::integer AS state_value, reason, created_at, updated_at, version
FROM dispatch_record
WHERE session_id = sqlc.arg(session_id) AND environment_name = sqlc.arg(environment_name) AND environment_uid = sqlc.arg(environment_uid)::uuid
    AND (sqlc.arg(before)::bigint = 0 OR position < sqlc.arg(before)::bigint)
ORDER BY position DESC LIMIT sqlc.arg(row_limit);

-- name: BatchGetDispatches :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.environment_name)::text AS environment_name,
    COALESCE(d.receipt_uid, d.environment_uid)::text AS environment_uid, d.operation_value, d.state_value, d.reason,
    d.admission, d.delivery_blocker, d.wake_assessment, d.created_at, d.updated_at, d.command
FROM dispatch_record d
WHERE d.session_id = sqlc.arg(session_id) AND d.environment_name = sqlc.arg(environment_name) AND d.environment_uid = sqlc.arg(environment_uid)::uuid
    AND d.command_id = ANY(sqlc.arg(command_ids)::varchar[]);
