-- Wake budgets name public tables: an Environments transaction can debit them under its own search_path.

-- name: DeleteExpiredServiceWakeAttempts :exec
DELETE FROM public.service_wake_attempt WHERE attempted_at <= $1;

-- name: DeleteExpiredWakeAttempts :exec
DELETE FROM public.wake_attempt WHERE attempted_at <= $1;

-- oldest is meaningful only when attempts > 0.
-- name: ServiceWakeBudget :one
SELECT count(*) AS attempts, COALESCE(min(attempted_at), sqlc.arg(window_start))::timestamptz AS oldest,
    (count(*) FILTER (WHERE sandbox_uid = sqlc.arg(sandbox_uid) AND wake_generation = sqlc.arg(wake_generation)) > 0)::bool AS duplicate
FROM public.service_wake_attempt WHERE attempted_at > sqlc.arg(window_start) AND service_spiffe_id = sqlc.arg(service_spiffe_id);

-- name: AccountWakeBudget :one
SELECT count(*) AS attempts, COALESCE(min(attempted_at), sqlc.arg(window_start))::timestamptz AS oldest,
    (count(*) FILTER (WHERE sandbox_uid = sqlc.arg(sandbox_uid) AND wake_generation = sqlc.arg(wake_generation)) > 0)::bool AS duplicate
FROM public.wake_attempt WHERE attempted_at > sqlc.arg(window_start)
    AND caller_namespace = sqlc.arg(caller_namespace) AND caller_name = sqlc.arg(caller_name) AND caller_uid IN (sqlc.arg(caller_uid), '');

-- name: InsertServiceWakeAttempt :exec
INSERT INTO public.service_wake_attempt (sandbox_uid, wake_generation, attempted_at, service_spiffe_id) VALUES ($1, $2, $3, $4);

-- name: InsertWakeAttempt :exec
INSERT INTO public.wake_attempt (sandbox_uid, wake_generation, attempted_at, caller_namespace, caller_name, caller_uid)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: NoteDispatchWaking :execrows
UPDATE dispatch SET wake_from_incarnation = COALESCE(dispatch.wake_from_incarnation, sqlc.arg(incarnation)::text),
    wake_assessment = sqlc.arg(wake_assessment), updated_at = now()
WHERE dispatch.command_id = sqlc.arg(command_id) AND dispatch.session_id = sqlc.arg(session_id) AND dispatch.state_value = sqlc.arg(waiting_state)
    AND EXISTS (SELECT 1 FROM session WHERE session.session_id = sqlc.arg(session_id) AND session.closed_at IS NULL);

-- name: NoteSessionWaking :execrows
UPDATE session SET wake_from_incarnation = COALESCE(session.wake_from_incarnation, sqlc.arg(incarnation)::text),
    wake_assessment = sqlc.arg(wake_assessment), updated_at = now()
WHERE session.session_id = sqlc.arg(target_id) AND session.session_id = sqlc.arg(session_id) AND session.state_value = sqlc.arg(waiting_state)
    AND EXISTS (SELECT 1 FROM session open WHERE open.session_id = sqlc.arg(session_id) AND open.closed_at IS NULL);

-- name: NoteDispatchWakeRequestedAt :one
UPDATE dispatch SET wake_requested_at = sqlc.arg(requested_at)::timestamptz, updated_at = now()
WHERE command_id = sqlc.arg(command_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state) AND wake_requested_at IS NULL
RETURNING wake_requested_at::timestamptz;

-- name: NoteSessionWakeRequestedAt :one
UPDATE session SET wake_requested_at = sqlc.arg(requested_at)::timestamptz, updated_at = now()
WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state) AND wake_requested_at IS NULL
RETURNING wake_requested_at::timestamptz;

-- name: DispatchWakeRequestedAt :one
SELECT wake_requested_at FROM dispatch WHERE command_id = sqlc.arg(command_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state);

-- name: SessionWakeRequestedAt :one
SELECT wake_requested_at FROM session WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state);

-- name: ClearDispatchWakeState :execrows
UPDATE dispatch SET wake_from_incarnation = NULL, wake_requested_at = NULL, updated_at = now()
WHERE command_id = sqlc.arg(command_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state)
    AND (wake_from_incarnation IS NOT NULL OR wake_requested_at IS NOT NULL);

-- name: ClearSessionWakeState :execrows
UPDATE session SET wake_from_incarnation = NULL, wake_requested_at = NULL, updated_at = now()
WHERE session_id = sqlc.arg(target_id) AND session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(waiting_state)
    AND (wake_from_incarnation IS NOT NULL OR wake_requested_at IS NOT NULL);

-- name: LockDispatchWakeRequest :one
SELECT dispatch.wake_requested_at::timestamptz FROM dispatch WHERE dispatch.command_id = sqlc.arg(command_id)
    AND dispatch.session_id = sqlc.arg(session_id) AND dispatch.state_value = sqlc.arg(waiting_state) AND dispatch.wake_requested_at IS NOT NULL
    AND EXISTS (SELECT 1 FROM session WHERE session.session_id = sqlc.arg(session_id) AND session.closed_at IS NULL)
FOR UPDATE OF dispatch;

-- name: LockSessionWakeRequest :one
SELECT session.wake_requested_at::timestamptz FROM session WHERE session.session_id = sqlc.arg(target_id)
    AND session.session_id = sqlc.arg(session_id) AND session.state_value = sqlc.arg(waiting_state) AND session.wake_requested_at IS NOT NULL
    AND EXISTS (SELECT 1 FROM session open WHERE open.session_id = sqlc.arg(session_id) AND open.closed_at IS NULL)
FOR UPDATE OF session;

-- name: FailExpiredDispatchWake :one
UPDATE dispatch AS d SET state_value = CASE WHEN d.delivery_attempted THEN sqlc.arg(unknown_state)::integer ELSE sqlc.arg(failed_state)::integer END,
    reason = sqlc.arg(reason)::text, updated_at = sqlc.arg(now), delivery_blocker = COALESCE(sqlc.narg(blocker)::bytea, d.delivery_blocker),
    wake_assessment = sqlc.arg(wake_assessment)
WHERE d.command_id = sqlc.arg(command_id) AND d.session_id = sqlc.arg(session_id) AND d.state_value = sqlc.arg(queued_state)
RETURNING d.*;

-- name: FailExpiredSessionWake :one
UPDATE session SET state_value = sqlc.arg(failed_state), reason = sqlc.arg(reason)::text, updated_at = sqlc.arg(now),
    delivery_blocker = COALESCE(sqlc.narg(blocker)::bytea, session.delivery_blocker), wake_assessment = sqlc.arg(wake_assessment)
WHERE session.session_id = sqlc.arg(target_id) AND session.session_id = sqlc.arg(session_id) AND session.state_value = sqlc.arg(waiting_state)
RETURNING sqlc.embed(session),
    COALESCE((session.sandbox_uid, session.activity_epoch) IN (SELECT w.sandbox_uid, w.stream_epoch FROM sandbox_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session.activity_epoch IN (SELECT w.stream_epoch FROM sandbox_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session.session_id
        AND p.environment_name = session.sandbox_name AND p.environment_uid = session.sandbox_uid) AS placement_generation;
