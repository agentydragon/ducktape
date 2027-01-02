-- Wake budgets name public tables: an Environments transaction can debit them under its own search_path.

-- name: DeleteExpiredServiceWakeAttempts :exec
DELETE FROM public.service_wake_reservation WHERE attempted_at <= $1;

-- name: DeleteExpiredWakeAttempts :exec
DELETE FROM public.identity_wake_reservation WHERE attempted_at <= $1;

-- oldest is meaningful only when attempts > 0.
-- name: ServiceWakeBudget :one
SELECT count(*) AS attempts, COALESCE(min(attempted_at), sqlc.arg(window_start))::timestamptz AS oldest,
    (count(*) FILTER (WHERE environment_uid = sqlc.arg(environment_uid) AND wake_generation = sqlc.arg(wake_generation)) > 0)::bool AS duplicate
FROM public.service_wake_reservation WHERE attempted_at > sqlc.arg(window_start) AND service_spiffe_id = sqlc.arg(service_spiffe_id);

-- name: IdentityWakeBudget :one
SELECT count(*) AS attempts, COALESCE(min(attempted_at), sqlc.arg(window_start))::timestamptz AS oldest,
    (count(*) FILTER (WHERE environment_uid = sqlc.arg(environment_uid) AND wake_generation = sqlc.arg(wake_generation)) > 0)::bool AS duplicate
FROM public.identity_wake_reservation WHERE attempted_at > sqlc.arg(window_start)
    AND caller_uid = sqlc.arg(caller_uid);

-- name: InsertServiceWakeAttempt :exec
INSERT INTO public.service_wake_reservation (environment_uid, wake_generation, attempted_at, service_spiffe_id) VALUES ($1, $2, $3, $4);

-- name: InsertWakeAttempt :exec
INSERT INTO public.identity_wake_reservation (environment_uid, wake_generation, attempted_at, caller_uid)
VALUES ($1, $2, $3, $4);

-- name: NoteDispatchWaking :execrows
UPDATE dispatch_record SET wake_from_incarnation = COALESCE(dispatch_record.wake_from_incarnation, sqlc.arg(incarnation)::text),
    wake_assessment = sqlc.arg(wake_assessment), updated_at = now()
WHERE dispatch_record.command_id = sqlc.arg(command_id) AND dispatch_record.session_id = sqlc.arg(session_id) AND dispatch_record.state_value = sqlc.arg(waiting_state)
    AND EXISTS (SELECT 1 FROM session_record WHERE session_record.session_id = sqlc.arg(session_id) AND session_record.closed_at IS NULL);

-- name: NoteSessionWaking :execrows
UPDATE session_record SET wake_from_incarnation = COALESCE(session_record.wake_from_incarnation, sqlc.arg(incarnation)::text),
    wake_assessment = sqlc.arg(wake_assessment), updated_at = now()
WHERE session_record.session_id = sqlc.arg(target_id) AND session_record.session_id = sqlc.arg(session_id) AND session_record.state_value = sqlc.arg(waiting_state)
    AND EXISTS (SELECT 1 FROM session_record open WHERE open.session_id = sqlc.arg(session_id) AND open.closed_at IS NULL);

-- name: NoteDispatchWakeRequestedAt :one
UPDATE dispatch_record SET wake_requested_at = sqlc.arg(requested_at)::timestamptz, updated_at = now()
WHERE command_id = sqlc.arg(command_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state) AND wake_requested_at IS NULL
RETURNING wake_requested_at::timestamptz;

-- name: NoteSessionWakeRequestedAt :one
UPDATE session_record SET wake_requested_at = sqlc.arg(requested_at)::timestamptz, updated_at = now()
WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state) AND wake_requested_at IS NULL
RETURNING wake_requested_at::timestamptz;

-- name: DispatchWakeRequestedAt :one
SELECT wake_requested_at FROM dispatch_record WHERE command_id = sqlc.arg(command_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state);

-- name: SessionWakeRequestedAt :one
SELECT wake_requested_at FROM session_record WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state);

-- name: ClearDispatchWakeState :execrows
UPDATE dispatch_record SET wake_from_incarnation = NULL, wake_requested_at = NULL, updated_at = now()
WHERE command_id = sqlc.arg(command_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state)
    AND (wake_from_incarnation IS NOT NULL OR wake_requested_at IS NOT NULL);

-- name: ClearSessionWakeState :execrows
UPDATE session_record SET wake_from_incarnation = NULL, wake_requested_at = NULL, updated_at = now()
WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state)
    AND (wake_from_incarnation IS NOT NULL OR wake_requested_at IS NOT NULL);

-- name: LockDispatchWakeRequest :one
SELECT dispatch_record.wake_requested_at::timestamptz FROM dispatch_record WHERE dispatch_record.command_id = sqlc.arg(command_id)
    AND dispatch_record.session_id = sqlc.arg(session_id) AND dispatch_record.state_value = sqlc.arg(waiting_state) AND dispatch_record.wake_requested_at IS NOT NULL
    AND EXISTS (SELECT 1 FROM session_record WHERE session_record.session_id = sqlc.arg(session_id) AND session_record.closed_at IS NULL)
FOR UPDATE OF dispatch_record;

-- name: LockSessionWakeRequest :one
SELECT session_record.wake_requested_at::timestamptz FROM session_record WHERE session_record.session_id = sqlc.arg(target_id)
    AND session_record.session_id = sqlc.arg(session_id) AND session_record.state_value = sqlc.arg(waiting_state) AND session_record.wake_requested_at IS NOT NULL
    AND EXISTS (SELECT 1 FROM session_record open WHERE open.session_id = sqlc.arg(session_id) AND open.closed_at IS NULL)
FOR UPDATE OF session_record;

-- name: FailExpiredDispatchWake :one
UPDATE dispatch_record AS d SET state_value = CASE WHEN d.delivery_attempted THEN sqlc.arg(unknown_state)::integer ELSE sqlc.arg(failed_state)::integer END,
    reason = sqlc.arg(reason)::text, updated_at = sqlc.arg(now), delivery_blocker_kind = COALESCE(sqlc.narg(blocker_kind)::integer, d.delivery_blocker_kind),
    wake_assessment = sqlc.arg(wake_assessment)
WHERE d.command_id = sqlc.arg(command_id) AND d.session_id = sqlc.arg(session_id) AND d.state_value = sqlc.arg(queued_state)
RETURNING d.*;

-- name: FailExpiredSessionWake :one
UPDATE session_record SET state_value = sqlc.arg(failed_state), reason = sqlc.arg(reason)::text, updated_at = sqlc.arg(now),
    delivery_blocker_kind = COALESCE(sqlc.narg(blocker_kind)::integer, session_record.delivery_blocker_kind), wake_assessment = sqlc.arg(wake_assessment)
WHERE session_record.session_id = sqlc.arg(target_id) AND session_record.session_id = sqlc.arg(session_id) AND session_record.state_value = sqlc.arg(waiting_state)
RETURNING sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation;
