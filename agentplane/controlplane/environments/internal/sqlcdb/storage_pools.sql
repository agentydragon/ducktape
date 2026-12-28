-- name: InsertStoragePool :one
INSERT INTO storage_pool (name, ceiling_bytes, initial_ceiling_bytes, caller, create_key)
VALUES ($1,$2,$2,$3,$4) ON CONFLICT DO NOTHING RETURNING uid;

-- name: InsertKubernetesPool :exec
INSERT INTO storage_pool_kubernetes (pool_uid, cluster_name, storage_class) VALUES ($1,$2,$3);

-- name: KubernetesPool :one
SELECT cluster_name, storage_class FROM storage_pool_kubernetes WHERE pool_uid=$1;

-- name: CreatedStoragePool :one
SELECT * FROM storage_pool WHERE caller=$1 AND create_key=$2 AND NOT retired;

-- name: LockStoragePool :one
SELECT * FROM storage_pool WHERE uid=$1 AND NOT retired FOR UPDATE;

-- name: StoragePoolUsage :one
SELECT COALESCE(sum(capacity_bytes), 0)::bigint AS requested_bytes
FROM environment_volume WHERE pool_uid=$1 AND NOT retired;

-- name: ListStoragePools :many
SELECT p.uid, p.name, k.cluster_name, k.storage_class, p.ceiling_bytes,
       COALESCE(sum(v.capacity_bytes), 0)::bigint AS requested_bytes
FROM storage_pool p JOIN storage_pool_kubernetes k ON k.pool_uid=p.uid LEFT JOIN environment_volume v ON v.pool_uid=p.uid AND NOT v.retired
WHERE NOT p.retired AND p.uid>$1 GROUP BY p.uid, k.pool_uid ORDER BY p.uid LIMIT $2;

-- name: StoragePoolByName :one
SELECT * FROM storage_pool WHERE name=$1 AND NOT retired;

-- name: SetStoragePoolCeiling :exec
UPDATE storage_pool SET ceiling_bytes=$2 WHERE uid=$1;

-- name: RetireStoragePool :exec
UPDATE storage_pool SET retired=true WHERE uid=$1;
