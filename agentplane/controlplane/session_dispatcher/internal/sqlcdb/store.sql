-- name: AdvisoryXactLock :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0));

-- name: AdvisoryXactLockShared :exec
SELECT pg_advisory_xact_lock_shared(hashtextextended(sqlc.arg(lock_key)::text, 0));

-- name: SandboxDeleted :one
SELECT EXISTS (SELECT 1 FROM public.deleted_sandbox WHERE sandbox_uid = $1);

-- FOR SHARE also conflicts with non-key updates to the deletion timestamp.
-- name: LockSandboxRecord :one
SELECT true AS present FROM environment_records.sandbox_record WHERE uid = $1 FOR SHARE;

-- name: EnvironmentDeleteRequested :one
SELECT (delete_requested_at IS NOT NULL)::bool AS deleted
FROM environment_records.environment_spec WHERE environment_uid = $1;

-- name: ClockTimestamp :one
SELECT clock_timestamp()::timestamptz AS now;
