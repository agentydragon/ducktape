-- name: ReadEnvironments :many
-- Read a consistent snapshot, including incomplete rows so decoding fails closed.
SELECT s.uid, s.namespace, s.name, s.resource_version::text AS resource_version,
    COALESCE(s.acting_identity_uid::text, '')::text AS acting_identity_uid,
    ra.generation, ra.incarnation_uid, ra.host, ra.port, ra.expected_peer_uri,
    ra.admission, ra.accepted_boot_id,
    d.details_proto, s.backend_proto,
    e.created_at, e.delete_requested_at, e.spec_generation, e.preset,
    e.claim_id, e.desired_running, e.wake_on_send, e.allow_service_account_resume,
    e.wake_generation, e.idle_suspend_after_ns, e.scope_runtime_state,
    l.idle_hold_generation, l.idle_suspend_at, l.incarnation_name,
    l.incarnation_uid AS current_uid, l.quiesced_incarnation_uid, l.quiesce_target_uid,
    l.quiesce_attempted_at, l.stop_acknowledged, l.quiescing, l.teardown_started, l.stopped_confirmed,
    l.operating_mode, l.suspended_by,
    e.harness_store_uid, e.workspace_volume_uid,
    hb.claim_name AS state_claim_name, hb.claim_uid AS state_claim_uid,
    hb.layout AS state_layout, hb.filesystem AS state_filesystem,
    wb.claim_name AS workspace_claim_name, wb.claim_uid AS workspace_claim_uid,
    wb.layout AS workspace_layout, wb.filesystem AS workspace_filesystem,
    c.pod_uid, c.last_vmi_uid, c.is_vm
FROM environment_record s
LEFT JOIN runtime_assignment ra ON ra.environment_uid = s.uid
LEFT JOIN environment_spec e ON e.environment_uid = s.uid
LEFT JOIN environment_lifecycle l ON l.environment_uid = s.uid
LEFT JOIN environment_record_details d ON d.environment_uid = s.uid
LEFT JOIN environment_volume_binding hb ON hb.environment_uid = s.uid AND hb.purpose = 'HarnessStore'
LEFT JOIN environment_volume_binding wb ON wb.environment_uid = s.uid AND wb.purpose = 'Workspace'
LEFT JOIN environment_runner_credential c ON c.environment_uid = s.uid
WHERE s.namespace = sqlc.arg(namespace) AND s.name > sqlc.arg(after_name)
    AND (sqlc.narg(exact_uid)::uuid IS NULL OR s.uid = sqlc.narg(exact_uid))
    AND (sqlc.narg(exact_name)::text IS NULL OR s.name = sqlc.narg(exact_name))
ORDER BY s.name LIMIT NULLIF(sqlc.arg(page_size)::bigint, 0);

-- name: ReadConditions :many
SELECT environment_uid, type, status, observed_generation, last_transition_time, reason, message
FROM environment_condition WHERE environment_uid = ANY(sqlc.arg(environment_uids)::uuid[])
ORDER BY environment_uid, position;

-- name: ReadIdleBlockers :many
SELECT environment_uid, reason, session_id
FROM environment_idle_blocker WHERE environment_uid = ANY(sqlc.arg(environment_uids)::uuid[])
ORDER BY environment_uid, position;

-- name: TryEnvironmentLock :one
SELECT pg_try_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0))::boolean;

-- name: TryBindingLock :one
SELECT pg_try_advisory_xact_lock_shared(hashtextextended(sqlc.arg(lock_key)::text, 0))::boolean;

-- Sample time after locking: a renewal may have waited past expiry.
-- name: ClaimController :one
WITH locked AS (
 SELECT uid,resource_version,controller_owner,controller_until FROM environment_record r
 WHERE r.uid=sqlc.arg(uid) AND r.resource_version=sqlc.arg(resource_version) FOR UPDATE
 ), decision AS MATERIALIZED (
 SELECT locked.*,clock_timestamp() AS instant FROM locked
 )
 UPDATE environment_record s SET
 resource_version=CASE WHEN d.controller_owner=sqlc.arg(holder)::text AND d.controller_until>d.instant
 THEN d.resource_version ELSE GREATEST(next_environment_version(),d.resource_version+1) END,
 controller_owner=sqlc.arg(holder)::text,controller_until=d.instant+sqlc.arg(micros)::bigint*interval '1 microsecond'
 FROM decision d WHERE s.uid=d.uid AND
 (d.controller_owner IS NULL OR d.controller_owner=sqlc.arg(holder)::text OR d.controller_until<=d.instant)
 RETURNING s.resource_version::text;

-- name: ReleaseController :exec
WITH released AS (
    UPDATE environment_record SET controller_until=clock_timestamp()
    WHERE controller_owner=sqlc.arg(holder)::text AND controller_until>clock_timestamp()
    RETURNING namespace,name
)
SELECT pg_notify(sqlc.arg(channel)::text, namespace || '/' || name) FROM released;

-- name: CheckController :one
SELECT EXISTS (
    SELECT 1 FROM environment_record
    WHERE uid=sqlc.arg(uid) AND resource_version=sqlc.arg(resource_version)
      AND controller_owner=sqlc.arg(holder)::text AND controller_until>clock_timestamp()
);

-- name: ControllerCounts :one
SELECT
 count(*) FILTER (WHERE controller_owner=sqlc.arg(holder)::text AND controller_until>statement_timestamp()) AS local,
 count(*) FILTER (WHERE controller_until<=statement_timestamp()) AS expired,
 count(*) FILTER (WHERE controller_owner IS NULL) AS unclaimed,
 GREATEST(0,extract(epoch FROM statement_timestamp()-min(controller_until)))::float8 AS oldest_expired_seconds
 FROM environment_record WHERE namespace=sqlc.arg(namespace);
