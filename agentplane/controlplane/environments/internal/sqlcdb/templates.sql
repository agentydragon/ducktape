-- name: Template :one
SELECT name, uid, spec FROM environment_template WHERE name = $1;

-- name: TemplateByUID :one
SELECT name, uid, spec FROM environment_template WHERE uid = $1;

-- name: TemplateNames :many
SELECT name FROM environment_template ORDER BY name;

-- name: CreatedTemplate :one
SELECT t.name, t.uid, t.spec FROM environment_template t
JOIN environment_template_create_key k ON k.template_uid = t.uid
WHERE k.name = $1 AND k.caller = $2 AND (k.key = $3 OR k.key_bytes = $4);

-- name: InsertTemplate :execrows
INSERT INTO environment_template (name, uid, spec) VALUES ($1, $2, $3)
ON CONFLICT (name) DO NOTHING;

-- name: InsertTemplateKey :exec
INSERT INTO environment_template_create_key (name, caller, key, key_bytes, digest, template_uid)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: TemplateKey :one
SELECT digest, template_uid FROM environment_template_create_key
WHERE name = $1 AND caller = $2 AND (key = $3 OR key_bytes = $4);

-- name: UpdateTemplate :exec
UPDATE environment_template SET spec = $2 WHERE name = $1;

-- name: DeleteTemplate :exec
DELETE FROM environment_template WHERE name = $1;

-- name: LockTemplate :one
SELECT uid FROM environment_template WHERE name = $1 FOR UPDATE;
