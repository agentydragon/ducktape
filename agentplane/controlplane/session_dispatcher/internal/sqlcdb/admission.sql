-- name: SessionHandoffInProgress :one
SELECT EXISTS (SELECT 1 FROM session_handoff WHERE session_id = $1 AND completed_at IS NULL);

-- name: CloseSessionAdmission :one
UPDATE session_record SET closed_at = now(), updated_at = now() WHERE session_record.session_id = $1
RETURNING sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation;

-- name: ReopenSessionAdmission :one
UPDATE session_record SET closed_at = NULL, updated_at = now() WHERE session_record.session_id = $1
RETURNING sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation;

-- name: ArchiveSession :one
UPDATE session_record SET archived_at = now(), closed_at = COALESCE(session_record.closed_at, now()), updated_at = now() WHERE session_record.session_id = $1
RETURNING sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation;

-- name: UnarchiveSession :one
UPDATE session_record SET archived_at = NULL, updated_at = now() WHERE session_record.session_id = $1
RETURNING sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation;

-- name: ReleaseClosedQueue :exec
UPDATE dispatch_record SET delivery_blocker_kind = NULL, updated_at = now()
WHERE session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(queued_state) AND delivery_blocker_kind = sqlc.arg(closed_kind)::integer;

-- name: HoldQueue :exec
UPDATE dispatch_record SET delivery_blocker_kind = sqlc.arg(closed_kind)::integer, updated_at = now()
WHERE session_id = sqlc.arg(session_id) AND state_value = sqlc.arg(queued_state);
