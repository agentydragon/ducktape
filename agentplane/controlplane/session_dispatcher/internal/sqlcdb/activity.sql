-- name: InsertSamplerActivityWatch :exec
INSERT INTO session_activity_watch (central_sampler) VALUES (true) ON CONFLICT DO NOTHING;

-- name: InsertEnvironmentActivityWatch :exec
INSERT INTO session_activity_watch (environment_uid) VALUES (sqlc.arg(environment_uid)::uuid) ON CONFLICT DO NOTHING;

-- name: ActivityStreamEpoch :one
SELECT stream_epoch FROM session_activity_watch WHERE holder = $1;

-- A NULL epoch stops late callbacks of an ended stream from committing.
-- name: SetActivityStreamEpoch :exec
UPDATE session_activity_watch SET stream_epoch = sqlc.narg(stream_epoch) WHERE holder = sqlc.arg(holder);

-- name: CentralActivityCandidates :many
SELECT session_id, spec, native_continuation, activity, activity_epoch
FROM session_record
WHERE sqlc.arg(full_scope)::boolean OR session_id = ANY(sqlc.arg(session_ids)::varchar[])
ORDER BY session_id;

-- name: EnvironmentActivityCandidates :many
SELECT session_id, spec, native_continuation, activity, activity_epoch
FROM session_record
WHERE environment_uid = sqlc.arg(environment_uid)::uuid
    AND (sqlc.arg(full_scope)::boolean OR session_id = ANY(sqlc.arg(session_ids)::varchar[]))
ORDER BY session_id;

-- name: SetNativeContinuation :exec
UPDATE session_record SET native_continuation = sqlc.arg(native_continuation), harness_store_uid = sqlc.arg(harness_store_uid)::uuid
WHERE session_id = sqlc.arg(session_id);

-- name: SetSessionActivity :exec
UPDATE session_record SET activity = sqlc.arg(activity), activity_epoch = sqlc.arg(activity_epoch)::uuid
WHERE session_id = sqlc.arg(session_id);

-- name: SessionPlacementsAfter :many
SELECT environment_name, environment_uid::text AS environment_uid, spec, version FROM session_record WHERE version > $1 ORDER BY version;

-- name: EnvironmentSessionSpecs :many
SELECT spec FROM session_record WHERE environment_uid = $1;

-- name: EnvironmentRecordsPresent :one
SELECT (to_regnamespace('environment_records') IS NOT NULL)::bool AS present;

-- Legacy Environment-owned stores have no Volume row; retired rows are tombstones.
-- name: LockHarnessStoreVolume :one
SELECT (purpose = 'HarnessStore' AND NOT deleting AND NOT retired)::bool AS live
FROM environment_records.environment_volume WHERE uid = $1 FOR SHARE;
