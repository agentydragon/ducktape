-- name: InsertVolume :execrows
INSERT INTO environment_volume (uid, purpose, layout, filesystem, capacity_bytes, pool_uid, identity_uid)
VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (uid) DO NOTHING;

-- name: InsertClaim :execrows
INSERT INTO environment_volume_kubernetes_claim (volume_uid, namespace, name, claim_uid)
VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: Volume :one
SELECT v.purpose, v.layout, v.filesystem, k.storage_class, v.capacity_bytes, v.pool_uid, v.identity_uid, c.namespace, c.name, c.claim_uid
FROM environment_volume v
JOIN storage_pool_kubernetes k ON k.pool_uid = v.pool_uid
LEFT JOIN environment_volume_kubernetes_claim c ON c.volume_uid = v.uid
WHERE v.uid = $1 AND NOT v.retired;

-- name: LockVolume :one
SELECT purpose, environment_uid, deleting, retired, allocation_started_at, allocation_uncertain
FROM environment_volume WHERE uid=$1 FOR UPDATE;

-- name: MarkDeleting :exec
UPDATE environment_volume SET deleting=true WHERE uid=$1 AND NOT retired;

-- name: RetireVolume :execrows
UPDATE environment_volume SET retired=true
WHERE uid=$1 AND deleting AND allocation_started_at IS NULL AND NOT allocation_uncertain AND NOT retired;

-- name: ActiveVolumes :many
SELECT uid FROM environment_volume WHERE NOT retired AND uid>$1 ORDER BY uid LIMIT $2;

-- name: VolumePage :many
SELECT v.uid, v.purpose, v.layout, v.filesystem, k.storage_class, v.capacity_bytes,
       v.pool_uid, v.identity_uid, c.namespace, c.name, c.claim_uid,
       COALESCE(v.environment_uid::text, '')::text AS environment_uid, v.deleting
FROM environment_volume v
JOIN storage_pool_kubernetes k ON k.pool_uid = v.pool_uid
LEFT JOIN environment_volume_kubernetes_claim c ON c.volume_uid = v.uid
WHERE NOT v.retired AND v.uid > sqlc.arg(after_uid)
ORDER BY v.uid
LIMIT sqlc.arg(page_limit);

-- name: BindVolume :one
UPDATE environment_volume v SET environment_uid=$1
FROM environment_volume_kubernetes_claim c
WHERE v.uid=$2 AND v.uid=c.volume_uid AND c.namespace=$3
AND v.purpose=$4 AND v.layout=$5 AND v.filesystem=$6
AND v.identity_uid=$7
AND v.environment_uid IS NULL AND NOT v.deleting AND NOT v.retired
RETURNING c.namespace,c.name,c.claim_uid;

-- name: MoveEnvironmentVolumes :exec
UPDATE environment_volume SET identity_uid=$2 WHERE environment_uid=$1 AND NOT retired;

-- name: AllocationStarted :one
SELECT allocation_started_at IS NOT NULL OR allocation_uncertain
FROM environment_volume WHERE uid=$1 AND NOT retired;

-- name: AllocationStatus :one
SELECT v.provision_id, v.allocation_revision, v.allocation_started_at,
v.deleting, v.retired, c.namespace, c.name, c.claim_uid
FROM environment_volume v LEFT JOIN environment_volume_kubernetes_claim c ON c.volume_uid=v.uid
WHERE v.uid=$1 FOR UPDATE OF v;

-- name: BeginAllocation :one
UPDATE environment_volume SET allocation_revision=allocation_revision+1,
allocation_started_at=clock_timestamp(), allocation_uncertain=true
WHERE uid=sqlc.arg(uid) AND (allocation_started_at IS NULL OR
allocation_started_at <= clock_timestamp() - (sqlc.arg(lease_seconds) * interval '1 second'))
RETURNING allocation_revision;

-- name: LockAllocation :one
SELECT allocation_revision, deleting, retired
FROM environment_volume WHERE uid=$1 FOR UPDATE;

-- name: ReadClaim :one
SELECT namespace,name,claim_uid FROM environment_volume_kubernetes_claim WHERE volume_uid=$1;

-- name: CreateClaim :exec
INSERT INTO environment_volume_kubernetes_claim (volume_uid,namespace,name,claim_uid) VALUES ($1,$2,$3,$4);

-- name: CompleteAllocation :execrows
UPDATE environment_volume SET allocation_started_at=NULL, allocation_uncertain=false
WHERE uid=$1 AND allocation_revision=$2;

-- name: FailAllocation :execrows
UPDATE environment_volume SET allocation_started_at=NULL
WHERE uid=$1 AND allocation_revision=$2 AND allocation_uncertain AND NOT deleting AND NOT retired;

-- name: VolumeOwner :one
SELECT COALESCE(environment_uid::text,'')::text AS environment_uid, deleting
FROM environment_volume WHERE uid=$1 AND NOT retired;

-- name: SharedVolumeSchema :one
SELECT (current_schema()='environment_records')::boolean;

-- name: OpenSessionRetainsVolume :one
SELECT EXISTS (SELECT 1 FROM public.session_record WHERE harness_store_uid=$1 AND closed_at IS NULL);

-- name: LockSessionTable :exec
LOCK TABLE public.session_record IN ACCESS SHARE MODE;

-- name: ContinuationIndexVerified :one
SELECT EXISTS (
    SELECT 1 FROM pg_catalog.pg_constraint
    WHERE conrelid = 'public.session_record'::regclass
    AND conname='session_continuation_is_indexed' AND contype='c' AND convalidated
);
