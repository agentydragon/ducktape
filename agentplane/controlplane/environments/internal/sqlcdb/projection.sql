-- name: ProjectSpec :exec
INSERT INTO environment_spec (
    environment_uid, created_at, delete_requested_at,
    spec_generation, preset,
    claim_id, desired_running, wake_on_send,
    allow_service_account_resume, wake_generation, idle_suspend_after_ns,
    scope_runtime_state, harness_store_uid, workspace_volume_uid
) VALUES (
    $1, $2, $3,
    $4, $5,
    $6, $7, $8,
    $9, $10, $11,
    $12, $13, $14
);

-- name: ProjectCreateReceipt :exec
INSERT INTO environment_create_receipt (
    environment_uid, creator_spiffe_id, initial_identity_uid,
    request_proto
) VALUES (
    $1, $2, $3,
    $4
) ON CONFLICT (environment_uid) DO NOTHING;

-- name: ProjectLifecycle :exec
INSERT INTO environment_lifecycle (
    environment_uid, idle_hold_generation, idle_suspend_at,
    incarnation_name, incarnation_uid, quiesced_incarnation_uid,
    quiesce_target_uid, quiesce_attempted_at, stop_acknowledged,
    quiescing, deletion_sessions_sealed, teardown_started,
    stopped_confirmed, operating_mode, suspended_by
) VALUES (
    $1, $2, $3,
    $4, $5, $6,
    $7, $8, $9,
    $10, $11, $12,
    $13, $14, $15
);

-- name: ProjectRunnerCredential :exec
INSERT INTO environment_runner_credential (
    environment_uid, pod_uid, last_vmi_uid,
    is_vm
) VALUES (
    $1, $2, $3,
    $4
);

-- name: ProjectIdleBlocker :exec
INSERT INTO environment_idle_blocker (
    environment_uid, position, reason, session_id
) VALUES (
    $1, $2, $3, $4
);

-- name: ProjectCondition :exec
INSERT INTO environment_condition (
    environment_uid, position, type, status,
    observed_generation, last_transition_time, reason, message
) VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8
);

-- name: ProjectVolumeBinding :exec
INSERT INTO environment_volume_binding (
    environment_uid, purpose, claim_name, claim_uid, layout, filesystem
) VALUES (
    $1, $2, $3, $4, $5, $6
);

-- name: HasEnvironmentLifecycle :one
SELECT EXISTS (SELECT FROM environment_lifecycle WHERE environment_uid = $1);

-- name: GetEnvironmentReceipt :one
SELECT creator_spiffe_id, initial_identity_uid, request_proto
FROM environment_create_receipt WHERE environment_uid = $1;

-- name: ProjectDetails :exec
INSERT INTO environment_record_details (environment_uid, details_proto) VALUES ($1, $2);
