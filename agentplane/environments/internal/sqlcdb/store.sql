-- name: GetAssigned :one
SELECT s.object, s.resource_version::text AS resource_version, COALESCE(s.template_uid::text, '')::text AS template_uid,
COALESCE(s.acting_identity_name, ''), COALESCE(s.acting_identity_uid::text, '')::text AS acting_identity_uid,
ra.generation, ra.incarnation_uid, ra.host, ra.port, ra.expected_peer_uri, ra.admission, ra.accepted_boot_id
FROM sandbox_record s LEFT JOIN runtime_assignment ra ON ra.environment_uid = s.uid
WHERE s.namespace = $1 AND s.name = $2;

-- name: GetSandbox :one
SELECT object, resource_version::text, COALESCE(template_uid::text, '')::text AS template_uid,
COALESCE(acting_identity_name, ''), COALESCE(acting_identity_uid::text, '')::text AS acting_identity_uid FROM sandbox_record
WHERE namespace = $1 AND name = $2;

-- name: ListAssigned :many
SELECT s.object, s.resource_version::text AS resource_version, COALESCE(s.template_uid::text, '')::text AS template_uid,
    COALESCE(s.acting_identity_name, ''),
COALESCE(s.acting_identity_uid::text, '')::text AS acting_identity_uid, ra.generation, ra.incarnation_uid, ra.host, ra.port,
ra.expected_peer_uri, ra.admission, ra.accepted_boot_id FROM sandbox_record s
LEFT JOIN runtime_assignment ra ON ra.environment_uid = s.uid
WHERE s.namespace = sqlc.arg(namespace) AND s.name > sqlc.arg(after_name) ORDER BY s.name
    LIMIT NULLIF(sqlc.arg(page_size)::bigint,0);

-- name: ListSandboxes :many
SELECT s.object, s.resource_version::text AS resource_version, COALESCE(s.template_uid::text, '')::text AS template_uid,
    COALESCE(s.acting_identity_name, ''),
COALESCE(s.acting_identity_uid::text, '')::text AS acting_identity_uid FROM sandbox_record s
    WHERE s.namespace = sqlc.arg(namespace) AND s.name > sqlc.arg(after_name) ORDER BY s.name
    LIMIT NULLIF(sqlc.arg(page_size)::bigint,0);

-- name: SandboxName :one
SELECT name FROM sandbox_record WHERE namespace = $1 AND uid = $2;

-- name: TrySandboxLock :one
SELECT pg_try_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0))::boolean;

-- name: TryBindingLock :one
SELECT pg_try_advisory_xact_lock_shared(hashtextextended(sqlc.arg(lock_key)::text, 0))::boolean;

-- name: ClaimController :one
UPDATE sandbox_record SET
 resource_version=CASE WHEN controller_owner=sqlc.arg(holder)::text AND controller_until>statement_timestamp()
 THEN resource_version ELSE GREATEST(nextval('sandbox_record_version'),resource_version+1) END,
 controller_owner=sqlc.arg(holder)::text,controller_until=clock_timestamp()+sqlc.arg(micros)::bigint*interval '1 microsecond'
 WHERE uid=$1 AND resource_version=$2 AND
 (controller_owner IS NULL OR controller_owner=sqlc.arg(holder)::text OR controller_until<=statement_timestamp())
 RETURNING resource_version::text;

-- name: ReleaseController :exec
WITH released AS (
    UPDATE sandbox_record SET controller_until=clock_timestamp()
    WHERE controller_owner=sqlc.arg(holder)::text AND controller_until>clock_timestamp()
    RETURNING namespace,name
)
SELECT pg_notify(sqlc.arg(channel)::text, namespace || '/' || name) FROM released;

-- name: CheckController :one
SELECT COALESCE(controller_owner=sqlc.arg(holder)::text AND controller_until>clock_timestamp(),false)::boolean AS owned,
    (controller_owner IS NULL)::boolean AS legacy
FROM sandbox_record WHERE uid=sqlc.arg(uid) AND resource_version=sqlc.arg(resource_version);
