-- name: LockUnprojectedEnvironments :many
SELECT r.uid,r.object FROM sandbox_record r
 WHERE NOT EXISTS (SELECT FROM environment_spec e WHERE e.environment_uid=r.uid)
 ORDER BY r.uid FOR UPDATE OF r;

-- name: LockEnvironmentInventory :many
SELECT uid, object FROM sandbox_record ORDER BY uid FOR UPDATE;

-- name: RetireCreateAnnotation :exec
UPDATE sandbox_record SET object = sqlc.arg(object),
    resource_version = GREATEST(nextval('sandbox_record_version'), resource_version + 1)
WHERE uid = sqlc.arg(uid);

-- name: ProjectSpec :exec
-- Goose 21-23 run against the original NOT NULL column without a default.
INSERT INTO environment_spec (
    environment_uid, created_at, delete_requested_at,
    spec_generation, template_name, preset,
    claim_id, desired_running, wake_on_send,
    allow_service_account_resume, wake_generation, idle_suspend_after_ns,
    scope_runtime_state, bootstrap_utf8
) VALUES (
    $1, $2, $3,
    $4, $5, $6,
    $7, $8, $9,
    $10, $11, $12,
    $13, ''::bytea
);

-- name: ReadEnvironment :one
-- ReadEnvironments as it was at Goose 25-26, with a NULL for each column added since.
SELECT s.uid, s.namespace, s.name, s.resource_version::text AS resource_version,
    COALESCE(s.template_uid::text, '')::text AS template_uid,
    COALESCE(s.acting_identity_name, '')::text AS acting_identity_name,
    COALESCE(s.acting_identity_uid::text, '')::text AS acting_identity_uid,
    ra.generation, ra.incarnation_uid, ra.host, ra.port, ra.expected_peer_uri,
    ra.admission, ra.accepted_boot_id,
    d.details_proto, NULL::bytea AS kubernetes_pod_proto,
    e.created_at, e.delete_requested_at, e.spec_generation, e.template_name, e.preset,
    e.claim_id, e.desired_running, e.wake_on_send, e.allow_service_account_resume,
    e.wake_generation, e.idle_suspend_after_ns, e.scope_runtime_state,
    l.idle_hold_generation, l.idle_suspend_at, l.incarnation_name,
    l.incarnation_uid AS current_uid, l.quiesced_incarnation_uid, l.quiesce_target_uid,
    l.quiesce_attempted_at, l.stop_acknowledged, l.quiescing, l.teardown_started, l.stopped_confirmed,
    c.pod_uid, c.last_vmi_uid, c.is_vm
FROM sandbox_record s
LEFT JOIN runtime_assignment ra ON ra.environment_uid = s.uid
LEFT JOIN environment_spec e ON e.environment_uid = s.uid
LEFT JOIN environment_lifecycle l ON l.environment_uid = s.uid
LEFT JOIN environment_record_details d ON d.environment_uid = s.uid
LEFT JOIN environment_runner_credential c ON c.environment_uid = s.uid
WHERE s.uid = $1;
