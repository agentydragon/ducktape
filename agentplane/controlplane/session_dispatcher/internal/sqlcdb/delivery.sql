-- name: SessionHeadDispatch :one
SELECT d.* FROM dispatch_record AS d WHERE d.session_id = sqlc.arg(session_id) AND d.state_value = sqlc.arg(queued_state)
    AND NOT EXISTS (SELECT 1 FROM dispatch_record earlier WHERE earlier.session_id = d.session_id
        AND earlier.position < d.position AND earlier.state_value IN (sqlc.arg(queued_state), sqlc.arg(delivering_state)))
    AND NOT EXISTS (SELECT 1 FROM session_record o WHERE o.session_id = d.session_id
        AND (o.state_value IN (sqlc.arg(session_waiting_state), sqlc.arg(session_in_progress_state))
            OR o.closed_at IS NOT NULL OR o.environment_deleted_at IS NOT NULL))
ORDER BY d.position LIMIT 1;

-- WakeCommands includes cancelled work that can still have an external wake in flight.
-- name: WakeCommands :many
SELECT * FROM dispatch_record
WHERE session_id = sqlc.arg(session_id) AND environment_uid = sqlc.arg(environment_uid)::text::uuid
    AND (state_value = sqlc.arg(queued_state) OR wake_from_incarnation IS NOT NULL)
ORDER BY position;

-- name: MarkDeliveryAttempt :one
UPDATE dispatch_record AS d
SET delivery_attempted = d.delivery_attempted OR (o.closed_at IS NULL),
    state_value = CASE WHEN o.closed_at IS NOT NULL THEN sqlc.arg(queued_state)::integer ELSE d.state_value END,
    delivery_blocker_kind = CASE WHEN o.closed_at IS NOT NULL THEN sqlc.arg(closed_kind)::integer ELSE d.delivery_blocker_kind END,
    updated_at = CASE WHEN o.closed_at IS NOT NULL THEN now() ELSE d.updated_at END
FROM session_record AS o
WHERE d.command_id = sqlc.arg(command_id) AND d.session_id = sqlc.arg(session_id) AND o.session_id = d.session_id
    AND d.state_value = sqlc.arg(delivering_state)
RETURNING (o.closed_at IS NULL)::bool AS marked;

-- name: SettleDispatch :one
UPDATE dispatch_record AS d
SET state_value = CASE WHEN sqlc.arg(to_state)::integer = sqlc.arg(failed_state)::integer AND d.state_value = sqlc.arg(queued_state)::integer
        AND d.delivery_attempted THEN sqlc.arg(unknown_state)::integer ELSE sqlc.arg(to_state)::integer END,
    reason = sqlc.narg(reason), admission = sqlc.narg(admission), updated_at = now(),
    delivery_blocker_kind = CASE WHEN sqlc.arg(to_state)::integer = sqlc.arg(queued_state)::integer AND o.closed_at IS NOT NULL
        THEN sqlc.arg(closed_kind)::integer ELSE d.delivery_blocker_kind END
FROM session_record AS o
WHERE d.command_id = sqlc.arg(command_id) AND d.session_id = sqlc.arg(session_id) AND o.session_id = d.session_id
    AND d.state_value = ANY(sqlc.arg(from_states)::integer[])
    AND (d.state_value <> sqlc.arg(queued_state)::integer OR o.closed_at IS NULL)
RETURNING d.*;

-- name: SettleSession :one
UPDATE session_record SET state_value = sqlc.arg(to_state), reason = sqlc.narg(reason), updated_at = now()
WHERE session_record.session_id = sqlc.arg(target_id) AND session_record.session_id = sqlc.arg(session_id) AND session_record.state_value = ANY(sqlc.arg(from_states)::integer[])
    AND (session_record.state_value <> sqlc.arg(waiting_state)::integer OR session_record.closed_at IS NULL)
RETURNING sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation;

-- name: RejectQueuedDispatches :exec
UPDATE dispatch_record SET state_value = CASE WHEN delivery_attempted THEN sqlc.arg(unknown_state)::integer ELSE sqlc.arg(failed_state)::integer END,
    reason = 'session_rejected', updated_at = now()
WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(queued_state);

-- name: RequeueDeliveringDispatches :execrows
UPDATE dispatch_record AS d
SET state_value = sqlc.arg(queued_state), reason = 'dispatcher_restarted', updated_at = now(),
    delivery_blocker_kind = CASE WHEN o.closed_at IS NOT NULL THEN sqlc.arg(closed_kind)::integer ELSE d.delivery_blocker_kind END
FROM session_record AS o WHERE d.session_id = sqlc.arg(session_id) AND o.session_id = d.session_id AND d.state_value = sqlc.arg(delivering_state);

-- name: RequeueInProgressSession :execrows
UPDATE session_record SET state_value = sqlc.arg(waiting_state), reason = 'dispatcher_restarted', updated_at = now()
WHERE session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(in_progress_state);

-- name: NoteDispatchWaiting :execrows
UPDATE dispatch_record SET reason = sqlc.arg(reason)::text, updated_at = now()
WHERE dispatch_record.command_id = sqlc.arg(command_id) AND dispatch_record.session_id = sqlc.arg(session_id) AND dispatch_record.state_value = sqlc.arg(queued_state)
    AND dispatch_record.reason IS DISTINCT FROM sqlc.arg(reason)::text
    AND EXISTS (SELECT 1 FROM session_record WHERE session_record.session_id = sqlc.arg(session_id) AND session_record.closed_at IS NULL);

-- name: NoteSessionWaiting :execrows
UPDATE session_record SET reason = sqlc.arg(reason)::text, updated_at = now()
WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state)
    AND reason IS DISTINCT FROM sqlc.arg(reason)::text AND closed_at IS NULL;

-- A preparation pass or an authorized wake may outlast a close. Keep its wake observation but
-- retain the closed blocker for held commands.
-- name: SetDispatchDeliveryAssessment :execrows
WITH desired AS (
    SELECT CASE WHEN session_record.closed_at IS NOT NULL THEN sqlc.arg(closed_kind)::integer ELSE sqlc.narg(blocker_kind)::integer END AS blocker_kind
    FROM session_record WHERE session_record.session_id = sqlc.arg(session_id)
)
UPDATE dispatch_record SET delivery_blocker_kind = desired.blocker_kind, wake_assessment = sqlc.arg(wake_assessment), updated_at = now()
FROM desired WHERE dispatch_record.command_id = sqlc.arg(command_id) AND dispatch_record.session_id = sqlc.arg(session_id)
    AND dispatch_record.state_value = sqlc.arg(queued_state)
    AND (dispatch_record.delivery_blocker_kind IS DISTINCT FROM desired.blocker_kind OR dispatch_record.wake_assessment IS DISTINCT FROM sqlc.arg(wake_assessment));

-- name: SetSessionDeliveryAssessment :execrows
UPDATE session_record SET delivery_blocker_kind = sqlc.narg(blocker_kind)::integer, wake_assessment = sqlc.arg(wake_assessment), updated_at = now()
WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state)
    AND (delivery_blocker_kind IS DISTINCT FROM sqlc.narg(blocker_kind)::integer OR wake_assessment IS DISTINCT FROM sqlc.arg(wake_assessment));
