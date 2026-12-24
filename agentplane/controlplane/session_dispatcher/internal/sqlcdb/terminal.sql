-- name: InsertDeletedSandbox :exec
INSERT INTO deleted_sandbox (sandbox_uid) VALUES ($1) ON CONFLICT DO NOTHING;

-- Inserting an expired placeholder also serializes acquisition of a missing lease row.
-- name: LockSandboxSessionLeases :exec
INSERT INTO session_delivery_lease (session_id, holder, expires_at)
SELECT session_id, sqlc.arg(holder)::uuid, '-infinity'::timestamptz FROM session WHERE sandbox_uid = sqlc.arg(sandbox_uid)
ORDER BY session_id ON CONFLICT (session_id) DO UPDATE SET session_id = EXCLUDED.session_id;

-- name: RetainDetachedInput :exec
UPDATE session SET environment_deleted_at = now(), retain_detached_input = true, updated_at = now()
WHERE session_id = ANY(sqlc.arg(session_ids)::text[]);

-- The sticky forwarding marker distinguishes an interrupted claim from an input that might
-- already have reached the old Runtime.
-- name: HoldRetainedInput :exec
WITH held AS (
    UPDATE dispatch SET state_value = sqlc.arg(queued_state), reason = NULL,
        wake_from_incarnation = NULL, wake_requested_at = NULL, delivery_blocker = NULL,
        wake_assessment = DEFAULT, updated_at = now()
    WHERE sandbox_uid = sqlc.arg(sandbox_uid) AND state_value IN (sqlc.arg(queued_state), sqlc.arg(delivering_state))
        AND NOT delivery_attempted AND operation_value = sqlc.arg(submit_input) AND session_id = ANY(sqlc.arg(session_ids)::text[])
    RETURNING session_id
)
SELECT pg_notify(sqlc.arg(channel)::text, s.session_id) FROM (SELECT DISTINCT held.session_id FROM held) s;

-- name: SettleDeletedSandboxDispatches :exec
WITH settled AS (
    UPDATE dispatch SET
        state_value = CASE WHEN delivery_attempted OR state_value = sqlc.arg(admitted_state)::integer
            THEN sqlc.arg(unknown_state)::integer ELSE sqlc.arg(failed_state)::integer END,
        reason = 'sandbox_deleted', updated_at = now()
    WHERE dispatch.sandbox_uid = sqlc.arg(sandbox_uid)
        AND (dispatch.state_value IN (sqlc.arg(queued_state), sqlc.arg(delivering_state))
            OR (dispatch.state_value = sqlc.arg(admitted_state) AND dispatch.operation_value = sqlc.arg(submit_input)))
        AND NOT (dispatch.state_value = sqlc.arg(queued_state) AND dispatch.operation_value = sqlc.arg(submit_input) AND NOT dispatch.delivery_attempted
            AND EXISTS (SELECT FROM session s WHERE s.session_id = dispatch.session_id AND s.retain_detached_input))
    RETURNING dispatch.session_id
)
SELECT pg_notify(sqlc.arg(channel)::text, s.session_id) FROM (SELECT DISTINCT settled.session_id FROM settled) s;

-- Older schemas allowed standalone dispatches. Preserve their existing cleanup.
-- name: DeleteStandaloneDispatches :exec
DELETE FROM dispatch d WHERE d.sandbox_uid = $1 AND NOT EXISTS
    (SELECT FROM session s WHERE (s.session_id, s.sandbox_name, s.sandbox_uid) = (d.session_id, d.sandbox_name, d.sandbox_uid));

-- name: EndSandboxSessions :exec
UPDATE session SET
    environment_deleted_at = COALESCE(environment_deleted_at, now()),
    state_value = CASE state_value WHEN sqlc.arg(waiting_state)::integer THEN sqlc.arg(failed_state)::integer
        WHEN sqlc.arg(in_progress_state)::integer THEN sqlc.arg(unknown_state)::integer ELSE state_value END,
    reason = CASE WHEN state_value IN (sqlc.arg(waiting_state), sqlc.arg(in_progress_state)) THEN 'sandbox_deleted' ELSE reason END,
    updated_at = CASE WHEN environment_deleted_at IS NULL THEN now() ELSE updated_at END
WHERE sandbox_uid = sqlc.arg(sandbox_uid) AND environment_deleted_at IS NULL;

-- name: DeleteSandboxSessionLeases :exec
DELETE FROM session_delivery_lease WHERE session_id IN (SELECT session_id FROM session WHERE sandbox_uid = $1);

-- name: ListSandboxUIDs :many
SELECT d.sandbox_uid::text AS sandbox_uid FROM dispatch d
WHERE NOT EXISTS (SELECT FROM deleted_sandbox e WHERE e.sandbox_uid = d.sandbox_uid)
UNION SELECT s.sandbox_uid::text FROM session s WHERE s.environment_deleted_at IS NULL;

-- name: ReadHandoff :one
SELECT previous_uid::text AS previous_uid, destination_name, destination_uid::text AS destination_uid,
    seal, history_transferred, (completed_at IS NOT NULL)::bool AS completed
FROM session_handoff WHERE session_id = $1 AND generation = $2;

-- name: InsertHandoff :execrows
INSERT INTO session_handoff (session_id, generation, previous_uid, destination_name, destination_uid, seal)
VALUES (sqlc.arg(session_id), sqlc.arg(generation), sqlc.arg(previous_uid), sqlc.arg(destination_name), sqlc.arg(destination_uid), sqlc.narg(seal))
ON CONFLICT DO NOTHING;

-- name: RecordHistoryTransfer :execrows
UPDATE session_handoff SET history_transferred = true WHERE session_id = $1 AND generation = $2 AND destination_uid = $3;

-- name: DeleteSessionLease :exec
DELETE FROM session_delivery_lease WHERE session_id = $1;

-- name: CompleteHandoff :execrows
UPDATE session_handoff SET completed_at = now()
WHERE session_id = sqlc.arg(session_id) AND generation = sqlc.arg(generation) AND previous_uid = sqlc.arg(previous_uid)
    AND destination_name = sqlc.arg(destination_name) AND destination_uid = sqlc.arg(destination_uid)
    AND (seal IS NULL OR history_transferred) AND completed_at IS NULL;

-- name: MoveSessionPlacement :exec
UPDATE session_placement SET generation = generation + 1, environment_name = sqlc.arg(environment_name)::text, environment_uid = sqlc.arg(environment_uid)::uuid
WHERE session_id = sqlc.arg(session_id);

-- name: MoveSession :exec
UPDATE session SET creation_spec = COALESCE(creation_spec, spec), spec = sqlc.arg(spec),
    sandbox_name = sqlc.arg(sandbox_name), sandbox_uid = sqlc.arg(sandbox_uid), environment_deleted_at = NULL, retain_detached_input = false,
    activity = NULL, activity_epoch = NULL, wake_from_incarnation = NULL, wake_requested_at = NULL,
    delivery_blocker = NULL, wake_assessment = DEFAULT, updated_at = now()
WHERE session_id = sqlc.arg(session_id);

-- name: MoveDispatches :exec
UPDATE dispatch SET
    receipt_name = CASE WHEN state_value <> sqlc.arg(queued_state) THEN COALESCE(receipt_name, sandbox_name) END,
    receipt_uid = CASE WHEN state_value <> sqlc.arg(queued_state) THEN COALESCE(receipt_uid, sandbox_uid) END,
    sandbox_name = sqlc.arg(sandbox_name), sandbox_uid = sqlc.arg(sandbox_uid)
WHERE session_id = sqlc.arg(session_id) AND sandbox_uid = sqlc.arg(previous_uid);
