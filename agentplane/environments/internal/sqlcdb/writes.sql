-- name: Now :one
SELECT now()::timestamptz;

-- name: InsertSandbox :one
INSERT INTO sandbox_record
(uid, namespace, name, object, resource_version, template_uid, acting_identity_name, acting_identity_uid)
VALUES (sqlc.arg(uid), sqlc.arg(namespace), sqlc.arg(name), sqlc.arg(object), nextval('sandbox_record_version'),
    (SELECT uid FROM environment_template t WHERE t.name = sqlc.arg(template_name) FOR KEY SHARE),
    NULLIF(sqlc.arg(identity_name)::text, ''), NULLIF(sqlc.arg(identity_uid)::text, '')::uuid)
ON CONFLICT DO NOTHING RETURNING resource_version::text, COALESCE(template_uid::text, '')::text AS template_uid;

-- name: DeleteSandbox :exec
DELETE FROM sandbox_record WHERE uid = $1;

-- name: UpdateSandbox :one
UPDATE sandbox_record SET object = sqlc.arg(object),
    acting_identity_name = NULLIF(sqlc.arg(identity_name)::text, ''),
    acting_identity_uid = NULLIF(sqlc.arg(identity_uid)::text, '')::uuid,
    resource_version = GREATEST(nextval('sandbox_record_version'), resource_version + 1)
WHERE uid = sqlc.arg(uid) RETURNING resource_version::text;

-- name: LockSandbox :one
SELECT object, resource_version::text, COALESCE(template_uid::text, '')::text AS template_uid,
    now()::timestamptz AS current_time_value,
COALESCE(acting_identity_name, ''), COALESCE(acting_identity_uid::text, '')::text AS acting_identity_uid FROM sandbox_record
WHERE namespace = $1 AND name = $2 FOR UPDATE;
