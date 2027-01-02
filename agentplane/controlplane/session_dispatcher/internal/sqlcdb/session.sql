-- Every Session read selects sqlc.embed(session_record) with activity_live and placement_generation, so
-- each query's row converts to GetSessionRow. A missing or mismatched host makes
-- placement_generation NULL, which fails the scan.

-- name: GetSession :one
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.session_id = $1;

-- name: ReadSessionOptions :one
SELECT options FROM session_record WHERE session_id = $1;

-- name: SetSessionOptions :execrows
UPDATE session_record SET options = sqlc.arg(options)
WHERE session_id = sqlc.arg(session_id) AND options <> sqlc.arg(options);

-- name: GetSessionForCaller :one
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR session_record.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]));

-- name: GetSessionForCallerForShare :one
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR session_record.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
FOR SHARE OF session_record;

-- name: GetSessionForCallerForUpdate :one
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.session_id = sqlc.arg(session_id)
    AND (sqlc.arg(privileged)::bool OR session_record.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
FOR UPDATE OF session_record;

-- name: ListSessionsForCaller :many
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.session_id > sqlc.arg(after)
    AND (sqlc.arg(privileged)::bool OR session_record.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY session_record.session_id LIMIT sqlc.arg(row_limit);

-- name: SessionsAfterVersion :many
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.version > sqlc.arg(after_version)
    AND (sqlc.arg(privileged)::bool OR session_record.execution_identity_uid::text = ANY(sqlc.arg(owner_uids)::text[]))
ORDER BY session_record.version LIMIT 100;

-- name: SessionHead :one
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.session_id = sqlc.arg(session_id) AND session_record.state_value = sqlc.arg(waiting_state)
    AND session_record.closed_at IS NULL AND session_record.environment_deleted_at IS NULL;

-- SessionsWithPendingWork includes stranded in-flight work even when no lease row exists.
-- name: SessionsWithPendingWork :many
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record
WHERE session_record.environment_deleted_at IS NULL AND (session_record.state_value = ANY(sqlc.arg(session_states)::integer[]) OR EXISTS (
    SELECT 1 FROM dispatch_record d WHERE d.session_id = session_record.session_id AND d.state_value = ANY(sqlc.arg(dispatch_states)::integer[])));

-- name: EnvironmentAcceptedSessionsForUpdate :many
SELECT sqlc.embed(session_record),
    COALESCE((session_record.environment_uid, session_record.activity_epoch) IN (SELECT w.environment_uid, w.stream_epoch FROM session_activity_watch w WHERE w.holder IS NOT NULL AND w.expires_at > clock_timestamp())
        OR session_record.activity_epoch IN (SELECT w.stream_epoch FROM session_activity_watch w WHERE w.central_sampler AND w.holder IS NOT NULL AND w.expires_at > clock_timestamp()), false)::bool AS activity_live,
    (SELECT p.generation FROM session_placement p WHERE p.session_id = session_record.session_id
        AND p.environment_uid IS NOT DISTINCT FROM session_record.environment_uid) AS placement_generation
FROM session_record WHERE session_record.environment_uid = sqlc.arg(environment_uid)::text::uuid AND session_record.environment_deleted_at IS NULL
    AND session_record.state_value = sqlc.arg(accepted_state) AND session_record.closed_at IS NULL
ORDER BY session_record.session_id FOR UPDATE OF session_record;

-- name: InsertSession :exec
INSERT INTO session_record
    (session_id, environment_uid, spec, options, setup_script, state_value, traceparent, created_at, updated_at, wake_assessment,
     execution_identity_uid, creator_identity_uid, creator_identity_pod_name, creator_identity_pod_uid,
     service_spiffe_id, delegated_identity_uid, action_request_id, action_execution_id)
VALUES (sqlc.arg(session_id), NULLIF(sqlc.arg(environment_uid)::text, '')::uuid, sqlc.arg(spec), COALESCE(sqlc.arg(options)::bytea, ''::bytea), sqlc.narg(setup_script),
    sqlc.arg(state_value), sqlc.arg(traceparent), now(), now(), sqlc.arg(wake_assessment),
    sqlc.arg(execution_identity_uid)::uuid,
    sqlc.narg(creator_identity_uid), sqlc.narg(creator_identity_pod_name), sqlc.narg(creator_identity_pod_uid),
    sqlc.narg(service_spiffe_id), sqlc.narg(delegated_identity_uid)::uuid,
    sqlc.narg(action_request_id)::uuid, sqlc.narg(action_execution_id)::uuid);

-- name: InsertSessionMailbox :exec
INSERT INTO session_mailbox (session_id) VALUES ($1);

-- name: EnvironmentSessions :many
SELECT session_id FROM session_record WHERE environment_uid = $1::text::uuid AND environment_deleted_at IS NULL;

-- Closed detached Sessions cannot reopen; their claims expire at the next sync. Live
-- Environments retain claims even across a reversible close. Keep the two claim conditions equal.
-- name: ListOpenSessionClaims :many
SELECT session_id, execution_identity_uid::text AS execution_identity_uid FROM session_record
WHERE environment_deleted_at IS NULL OR (retain_detached_input AND closed_at IS NULL);

-- name: ListEnvironmentSessionClaims :many
SELECT session_id, execution_identity_uid::text AS execution_identity_uid FROM session_record
WHERE environment_uid = $1::text::uuid AND NOT (environment_deleted_at IS NULL OR (retain_detached_input AND closed_at IS NULL));

-- name: SessionsWatchVersion :one
SELECT version FROM session_watch_version WHERE singleton;
