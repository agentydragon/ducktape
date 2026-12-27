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
