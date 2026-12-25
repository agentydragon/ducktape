-- name: SessionHandoffInProgress :one
SELECT EXISTS (SELECT 1 FROM session_handoff WHERE session_id = $1 AND completed_at IS NULL);

-- name: CloseSessionAdmission :one
UPDATE session SET closed_at = now(), updated_at = now() WHERE session.session_id = $1
RETURNING sqlc.embed(session),
    COALESCE((session.sandbox_uid, session.activity_epoch) IN (SELECT w.sandbox_uid, w.stream_epoch FROM sandbox_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session.activity_epoch IN (SELECT w.stream_epoch FROM sandbox_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session.session_id
        AND p.environment_name = session.sandbox_name AND p.environment_uid = session.sandbox_uid) AS placement_generation;

-- name: ReopenSessionAdmission :one
UPDATE session SET closed_at = NULL, updated_at = now() WHERE session.session_id = $1
RETURNING sqlc.embed(session),
    COALESCE((session.sandbox_uid, session.activity_epoch) IN (SELECT w.sandbox_uid, w.stream_epoch FROM sandbox_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session.activity_epoch IN (SELECT w.stream_epoch FROM sandbox_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session.session_id
        AND p.environment_name = session.sandbox_name AND p.environment_uid = session.sandbox_uid) AS placement_generation;

-- name: ArchiveSession :one
UPDATE session SET archived_at = now(), closed_at = COALESCE(session.closed_at, now()), updated_at = now() WHERE session.session_id = $1
RETURNING sqlc.embed(session),
    COALESCE((session.sandbox_uid, session.activity_epoch) IN (SELECT w.sandbox_uid, w.stream_epoch FROM sandbox_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session.activity_epoch IN (SELECT w.stream_epoch FROM sandbox_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session.session_id
        AND p.environment_name = session.sandbox_name AND p.environment_uid = session.sandbox_uid) AS placement_generation;

-- name: UnarchiveSession :one
UPDATE session SET archived_at = NULL, updated_at = now() WHERE session.session_id = $1
RETURNING sqlc.embed(session),
    COALESCE((session.sandbox_uid, session.activity_epoch) IN (SELECT w.sandbox_uid, w.stream_epoch FROM sandbox_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session.activity_epoch IN (SELECT w.stream_epoch FROM sandbox_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session.session_id
        AND p.environment_name = session.sandbox_name AND p.environment_uid = session.sandbox_uid) AS placement_generation;

-- name: ReleaseClosedQueue :exec
UPDATE dispatch SET delivery_blocker = NULL, updated_at = now()
WHERE session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(queued_state) AND delivery_blocker = sqlc.arg(closed_blocker)::bytea;

-- name: HoldQueue :exec
UPDATE dispatch SET delivery_blocker = sqlc.arg(closed_blocker)::bytea, updated_at = now()
WHERE session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(queued_state);
