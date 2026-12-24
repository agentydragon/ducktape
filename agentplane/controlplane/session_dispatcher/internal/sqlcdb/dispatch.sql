-- name: RetainsDetachedInput :one
SELECT EXISTS (SELECT FROM session WHERE session_id = $1 AND sandbox_uid = $2 AND retain_detached_input);

-- name: GetDispatch :one
SELECT * FROM dispatch WHERE command_id = $1;

-- name: CountQueuedDispatches :one
SELECT count(*) FROM dispatch WHERE session_id = $1 AND state_value = $2;

-- name: InsertDispatch :one
INSERT INTO dispatch
    (command_id, session_id, sandbox_name, sandbox_uid, operation_value, command, state_value, traceparent,
     created_at, updated_at, wake_assessment,
     actor_identity_name, actor_identity_uid, actor_identity_pod_name, actor_identity_pod_uid,
     service_spiffe_id, delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id)
VALUES (sqlc.arg(command_id), sqlc.arg(session_id), sqlc.arg(sandbox_name), sqlc.arg(sandbox_uid), sqlc.arg(operation_value),
    sqlc.arg(command), sqlc.arg(state_value), sqlc.arg(traceparent), now(), now(), sqlc.arg(wake_assessment),
    sqlc.narg(actor_identity_name), sqlc.narg(actor_identity_uid), sqlc.narg(actor_identity_pod_name), sqlc.narg(actor_identity_pod_uid),
    sqlc.narg(service_spiffe_id), sqlc.narg(delegated_identity_name), sqlc.narg(delegated_identity_uid)::uuid,
    sqlc.narg(action_request_id)::uuid, sqlc.narg(action_execution_id)::uuid)
RETURNING *;

-- name: GetDispatchForCaller :one
SELECT d.* FROM dispatch AS d
LEFT JOIN session o ON o.session_id = d.session_id AND o.sandbox_uid = d.sandbox_uid AND o.sandbox_name = d.sandbox_name
WHERE d.command_id = sqlc.arg(command_id)
    AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])));

-- name: CancelDispatchForCaller :one
UPDATE dispatch AS d SET state_value = sqlc.arg(cancelled_state), reason = 'sender', updated_at = now()
WHERE d.command_id = sqlc.arg(command_id) AND d.state_value = sqlc.arg(queued_state) AND NOT d.delivery_attempted
    AND (sqlc.arg(privileged)::bool OR EXISTS (
        SELECT 1 FROM session o WHERE o.session_id = d.session_id AND o.sandbox_uid = d.sandbox_uid AND o.sandbox_name = d.sandbox_name
            AND (o.execution_identity_name, o.execution_identity_uid::text) IN
                (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[]))))
RETURNING *;

-- Dispatch change rows (ListSessionDispatches, ListEnvironmentDispatches, BatchGetDispatches and
-- the DispatchChanges reads) select the same columns, so each row converts to ListSessionDispatchesRow.

-- name: ListSessionDispatches :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.sandbox_name)::text AS environment_name,
    COALESCE(d.receipt_uid, d.sandbox_uid)::text AS environment_uid, d.operation_value, d.state_value, d.reason,
    d.admission, d.delivery_blocker, d.wake_assessment, d.created_at, d.updated_at, NULL::bytea AS command, false AS deleted
FROM dispatch d LEFT JOIN session o ON o.session_id = d.session_id AND o.sandbox_uid = d.sandbox_uid AND o.sandbox_name = d.sandbox_name
WHERE d.session_id = sqlc.arg(session_id)
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])))
ORDER BY d.position;

-- name: ListEnvironmentDispatches :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.sandbox_name)::text AS environment_name,
    COALESCE(d.receipt_uid, d.sandbox_uid)::text AS environment_uid, d.operation_value, d.state_value, d.reason,
    d.admission, d.delivery_blocker, d.wake_assessment, d.created_at, d.updated_at, NULL::bytea AS command, false AS deleted
FROM dispatch d LEFT JOIN session o ON o.session_id = d.session_id AND o.sandbox_uid = d.sandbox_uid AND o.sandbox_name = d.sandbox_name
WHERE COALESCE(d.receipt_uid, d.sandbox_uid) = sqlc.arg(environment_uid)::uuid
    AND (COALESCE(cardinality(sqlc.arg(command_ids)::text[]), 0) = 0 OR d.command_id = ANY(sqlc.arg(command_ids)::text[]))
    AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])))
ORDER BY d.position;
