-- name: ProjectSpec :exec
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
    -- CLEANUP(added 2026-12-26): Drop bootstrap_utf8 in a new migration after
    -- the last old reader retires. Historical backfills also require a non-null value.
    $13, ''::bytea
);

-- name: ProjectCreateReceipt :exec
INSERT INTO environment_create_receipt (
    environment_uid, creator_spiffe_id, initial_identity_uid,
    request_proto
) VALUES (
    $1, $2, $3,
    $4
) ON CONFLICT (environment_uid) DO NOTHING;

-- name: ProjectInboxTag :exec
INSERT INTO environment_inbox_tag (
    environment_uid, tag
) VALUES (
    $1, $2
);

-- name: ProjectLifecycle :exec
INSERT INTO environment_lifecycle (
    environment_uid, idle_hold_generation, idle_suspend_at,
    incarnation_name, incarnation_uid, quiesced_incarnation_uid,
    quiesce_target_uid, quiesce_attempted_at, stop_acknowledged,
    quiescing, deletion_sessions_sealed, teardown_started,
    stopped_confirmed
) VALUES (
    $1, $2, $3,
    $4, $5, $6,
    $7, $8, $9,
    $10, $11, $12,
    $13
);

-- name: ProjectRunnerCredential :exec
INSERT INTO environment_runner_credential (
    environment_uid, pod_uid, last_vmi_uid,
    is_vm
) VALUES (
    $1, $2, $3,
    $4
);

-- name: ProjectFirecrackerSuspend :exec
INSERT INTO environment_firecracker_suspend (
    environment_uid, generation, idle_since,
    step
) VALUES (
    $1, $2, $3,
    $4
);

-- name: ProjectIdleBlocker :exec
INSERT INTO environment_idle_blocker (
    environment_uid, reason, session_id
) VALUES (
    $1, $2, $3
);

-- name: ProjectOwnedClaim :exec
INSERT INTO environment_owned_claim (
    environment_uid, purpose, claim_name,
    claim_uid, layout, filesystem
) VALUES (
    $1, $2, $3,
    $4, $5, $6
);

-- name: HasEnvironmentLifecycle :one
SELECT EXISTS (SELECT FROM environment_lifecycle WHERE environment_uid = $1);

-- name: GetEnvironmentReceipt :one
SELECT creator_spiffe_id, initial_identity_uid, request_proto
FROM environment_create_receipt WHERE environment_uid = $1;

-- name: ProjectDetails :exec
INSERT INTO environment_record_details (environment_uid, details_proto) VALUES ($1, $2);
