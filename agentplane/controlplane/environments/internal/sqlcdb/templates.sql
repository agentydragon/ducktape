-- name: Template :one
SELECT * FROM template_fields WHERE name = $1;

-- name: TemplateByUID :one
SELECT * FROM template_fields WHERE uid = $1;

-- name: TemplateNames :many
SELECT name FROM environment_template ORDER BY name;

-- name: CreatedTemplate :one
SELECT t.* FROM template_fields t
JOIN environment_template_create_key k ON k.template_uid = t.uid
WHERE k.name = $1 AND k.caller = $2 AND (k.key = $3 OR k.key_bytes = $4);

-- name: WriteTemplate :execrows
INSERT INTO environment_template (
    name, uid, backend, pod, vm, boot_image, runner_image, vcpu_count, memory_mib,
    state_name, state_claim, state_layout, state_filesystem,
    workspace_name, workspace_claim, workspace_layout, workspace_filesystem,
    runtime_name, runtime_claim, runtime_layout, runtime_filesystem
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
ON CONFLICT (name) DO UPDATE SET
    backend = EXCLUDED.backend,
    pod = EXCLUDED.pod,
    vm = EXCLUDED.vm,
    boot_image = EXCLUDED.boot_image,
    runner_image = EXCLUDED.runner_image,
    vcpu_count = EXCLUDED.vcpu_count,
    memory_mib = EXCLUDED.memory_mib,
    state_name = EXCLUDED.state_name,
    state_claim = EXCLUDED.state_claim,
    state_layout = EXCLUDED.state_layout,
    state_filesystem = EXCLUDED.state_filesystem,
    workspace_name = EXCLUDED.workspace_name,
    workspace_claim = EXCLUDED.workspace_claim,
    workspace_layout = EXCLUDED.workspace_layout,
    workspace_filesystem = EXCLUDED.workspace_filesystem,
    runtime_name = EXCLUDED.runtime_name,
    runtime_claim = EXCLUDED.runtime_claim,
    runtime_layout = EXCLUDED.runtime_layout,
    runtime_filesystem = EXCLUDED.runtime_filesystem
WHERE sqlc.arg(replace_existing)::boolean AND environment_template.uid = EXCLUDED.uid;

-- name: InsertTemplateKey :exec
INSERT INTO environment_template_create_key (name, caller, key, key_bytes, digest, template_uid)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: TemplateKey :one
SELECT digest, template_uid FROM environment_template_create_key
WHERE name = $1 AND caller = $2 AND (key = $3 OR key_bytes = $4);

-- name: DeleteTemplate :exec
DELETE FROM environment_template WHERE name = $1;

-- name: LockTemplate :one
SELECT uid FROM environment_template WHERE name = $1 FOR UPDATE;
