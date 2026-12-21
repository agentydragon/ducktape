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
