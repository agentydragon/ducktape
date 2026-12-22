-- name: ReadEnvironments :many
-- A single snapshot for both lookups and paged lists. Only transfer the
-- object for rows last written by a replica without binary details.
SELECT s.uid, s.namespace, s.name, s.resource_version::text AS resource_version,
    COALESCE(s.template_uid::text, '')::text AS template_uid,
    COALESCE(s.acting_identity_name, '')::text AS acting_identity_name,
    COALESCE(s.acting_identity_uid::text, '')::text AS acting_identity_uid,
    ra.generation, ra.incarnation_uid, ra.host, ra.port, ra.expected_peer_uri,
    ra.admission, ra.accepted_boot_id,
    CASE WHEN d.environment_uid IS NULL THEN s.object ELSE 'null'::json END::json AS object,
    d.details_proto,
    e.created_at, e.delete_requested_at, e.spec_generation, e.template_name, e.preset,
    e.claim_id, e.desired_running, e.wake_on_send, e.allow_service_account_resume,
    e.wake_generation, e.idle_suspend_after_ns, e.scope_runtime_state, e.bootstrap_utf8,
    l.idle_hold_generation, l.idle_suspend_at, l.incarnation_name,
    l.incarnation_uid AS current_uid, l.quiesced_incarnation_uid, l.quiesce_target_uid,
    l.quiesce_attempted_at, l.stop_acknowledged, l.quiescing, l.teardown_started, l.stopped_confirmed,
    c.pod_uid, c.last_vmi_uid, c.is_vm,
    f.generation AS suspend_generation, f.idle_since, COALESCE(f.step::text, '')::text AS suspend_step
FROM sandbox_record s
LEFT JOIN runtime_assignment ra ON ra.environment_uid = s.uid
LEFT JOIN environment_spec e ON e.environment_uid = s.uid
LEFT JOIN environment_lifecycle l ON l.environment_uid = s.uid
LEFT JOIN environment_record_details d ON d.environment_uid = s.uid
LEFT JOIN environment_runner_credential c ON c.environment_uid = s.uid
LEFT JOIN environment_firecracker_suspend f ON f.environment_uid = s.uid
WHERE s.namespace = sqlc.arg(namespace) AND s.name > sqlc.arg(after_name)
    AND (sqlc.narg(exact_name)::text IS NULL OR s.name = sqlc.narg(exact_name))
ORDER BY s.name LIMIT NULLIF(sqlc.arg(page_size)::bigint, 0);

-- name: SandboxName :one
SELECT name FROM sandbox_record WHERE namespace = $1 AND uid = $2;

-- name: TrySandboxLock :one
SELECT pg_try_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0))::boolean;

-- name: TryBindingLock :one
SELECT pg_try_advisory_xact_lock_shared(hashtextextended(sqlc.arg(lock_key)::text, 0))::boolean;

-- Sample time after locking: a renewal may have waited past expiry.
-- name: ClaimController :one
WITH locked AS (
 SELECT uid,resource_version,controller_owner,controller_until FROM sandbox_record r
 WHERE r.uid=sqlc.arg(uid) AND r.resource_version=sqlc.arg(resource_version) FOR UPDATE
 ), decision AS MATERIALIZED (
 SELECT locked.*,clock_timestamp() AS instant FROM locked
 )
 UPDATE sandbox_record s SET
 resource_version=CASE WHEN d.controller_owner=sqlc.arg(holder)::text AND d.controller_until>d.instant
 THEN d.resource_version ELSE GREATEST(nextval('sandbox_record_version'),d.resource_version+1) END,
 controller_owner=sqlc.arg(holder)::text,controller_until=d.instant+sqlc.arg(micros)::bigint*interval '1 microsecond'
 FROM decision d WHERE s.uid=d.uid AND
 (d.controller_owner IS NULL OR d.controller_owner=sqlc.arg(holder)::text OR d.controller_until<=d.instant)
 RETURNING s.resource_version::text;

-- name: ReleaseController :exec
WITH released AS (
    UPDATE sandbox_record SET controller_until=clock_timestamp()
    WHERE controller_owner=sqlc.arg(holder)::text AND controller_until>clock_timestamp()
    RETURNING namespace,name
)
SELECT pg_notify(sqlc.arg(channel)::text, namespace || '/' || name) FROM released;

-- name: CheckController :one
SELECT EXISTS (
    SELECT 1 FROM sandbox_record
    WHERE uid=sqlc.arg(uid) AND resource_version=sqlc.arg(resource_version)
      AND controller_owner=sqlc.arg(holder)::text AND controller_until>clock_timestamp()
);

-- name: ControllerCounts :one
SELECT
 count(*) FILTER (WHERE controller_owner=sqlc.arg(holder)::text AND controller_until>statement_timestamp()) AS local,
 count(*) FILTER (WHERE controller_until<=statement_timestamp()) AS expired,
 count(*) FILTER (WHERE controller_owner IS NULL) AS unclaimed,
 GREATEST(0,extract(epoch FROM statement_timestamp()-min(controller_until)))::float8 AS oldest_expired_seconds
 FROM sandbox_record WHERE namespace=sqlc.arg(namespace);
