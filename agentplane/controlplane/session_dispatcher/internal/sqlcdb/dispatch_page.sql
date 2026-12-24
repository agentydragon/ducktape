-- name: SessionAddressForCaller :one
SELECT session.sandbox_name, session.sandbox_uid::text AS sandbox_uid FROM session
WHERE session.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR (session.execution_identity_name, session.execution_identity_uid::text) IN
        (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])));

-- Only this Session's deletions can remove a row from a page traversal. A tombstone version is allocated
-- at deletion, so the global prune floor passes the frontier only once the traversal outlives retention.
-- name: DispatchesDeletedSince :one
SELECT (EXISTS (SELECT FROM dispatch_tombstone t WHERE t.session_id = sqlc.arg(session_id) AND t.version > sqlc.arg(frontier))
    OR (SELECT r.pruned_through > sqlc.arg(frontier) FROM dispatch_watch_retention r WHERE r.singleton))::bool AS deleted;

-- name: DispatchPage :many
SELECT position, command_id, COALESCE(operation_value, 0)::integer AS operation_value,
    COALESCE(state_value, 0)::integer AS state_value, reason, created_at, updated_at, version
FROM dispatch
WHERE session_id = sqlc.arg(session_id) AND sandbox_name = sqlc.arg(sandbox_name) AND sandbox_uid = sqlc.arg(sandbox_uid)::uuid
    AND (sqlc.arg(before)::bigint = 0 OR position < sqlc.arg(before)::bigint)
ORDER BY position DESC LIMIT sqlc.arg(row_limit);

-- Mixed-version writers may still issue DELETE. Migration 29's trigger protects retained records.
-- name: DispatchRetentionProtected :one
SELECT EXISTS (
    SELECT FROM pg_catalog.pg_trigger WHERE tgrelid = 'dispatch'::regclass
        AND tgname = 'keep_session_command_on_environment_deletion'
        AND tgfoid = to_regprocedure('keep_session_command_on_environment_deletion()')
        AND tgenabled IN ('O', 'A'));

-- name: BatchGetDispatches :many
SELECT d.version, d.command_id, d.session_id, COALESCE(d.receipt_name, d.sandbox_name)::text AS environment_name,
    COALESCE(d.receipt_uid, d.sandbox_uid)::text AS environment_uid, d.operation_value, d.state_value, d.reason,
    d.admission, d.delivery_blocker, d.wake_assessment, d.created_at, d.updated_at, d.command, false AS deleted
FROM dispatch d
WHERE d.session_id = sqlc.arg(session_id) AND d.sandbox_name = sqlc.arg(sandbox_name) AND d.sandbox_uid = sqlc.arg(sandbox_uid)::uuid
    AND d.command_id = ANY(sqlc.arg(command_ids)::varchar[])
UNION ALL
SELECT t.version, t.command_id, t.session_id, ''::text, ''::text, t.operation_value, t.state_value, t.reason, t.admission,
    t.delivery_blocker, t.wake_assessment, t.created_at, t.updated_at, NULL::bytea, true
FROM unnest(sqlc.arg(command_ids)::varchar[]) AS requested(command_id)
CROSS JOIN LATERAL (
    SELECT x.version, x.command_id, x.session_id, x.operation_value, x.state_value, x.reason, x.admission, x.delivery_blocker,
        x.wake_assessment, x.created_at, x.updated_at
    FROM dispatch_tombstone x
    WHERE x.command_id = requested.command_id AND x.session_id = sqlc.arg(session_id)
    ORDER BY x.version DESC LIMIT 1
) AS t
WHERE NOT EXISTS (SELECT FROM dispatch e WHERE e.command_id = requested.command_id AND e.session_id = sqlc.arg(session_id)
    AND e.sandbox_name = sqlc.arg(sandbox_name) AND e.sandbox_uid = sqlc.arg(sandbox_uid)::uuid);
