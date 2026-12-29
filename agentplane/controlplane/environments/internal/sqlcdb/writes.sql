-- name: Now :one
SELECT now()::timestamptz;

-- name: InsertEnvironment :one
INSERT INTO environment_record
(uid, namespace, name, resource_version, backend_proto, acting_identity_name, acting_identity_uid)
VALUES (sqlc.arg(uid), sqlc.arg(namespace), sqlc.arg(name), next_environment_version(),
    sqlc.arg(backend_proto),
    NULLIF(sqlc.arg(identity_name)::text, ''), NULLIF(sqlc.arg(identity_uid)::text, '')::uuid)
ON CONFLICT DO NOTHING RETURNING resource_version::text;

-- name: DeleteEnvironment :exec
DELETE FROM environment_record WHERE uid = $1;

-- name: UpdateEnvironment :one
UPDATE environment_record SET
    acting_identity_name = NULLIF(sqlc.arg(identity_name)::text, ''),
    acting_identity_uid = NULLIF(sqlc.arg(identity_uid)::text, '')::uuid,
    resource_version = GREATEST(next_environment_version(), resource_version + 1)
WHERE uid = sqlc.arg(uid) RETURNING resource_version::text;

-- name: LockEnvironment :one
SELECT now()::timestamptz AS current_time_value FROM environment_record
WHERE namespace = $1 AND name = $2 FOR UPDATE;


-- name: ClearEnvironmentFields :exec
DELETE FROM environment_spec WHERE environment_uid = $1;
