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
