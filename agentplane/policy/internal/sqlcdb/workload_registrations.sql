-- name: Authority :one
SELECT phase, epoch, source_revision FROM workload_registration_authority;

-- name: LockAuthority :one
SELECT phase, epoch, source_revision FROM workload_registration_authority  FOR SHARE;

-- name: ReadRegistration :one
SELECT uid, revision, object FROM workload_registration
WHERE namespace=$1 AND name=$2 AND NOT revoked;

-- name: InsertIssue :execrows
INSERT INTO workload_registration_issued_uri (uri, registration_uid)
VALUES ($1,$2) ON CONFLICT DO NOTHING;

-- name: InsertRegistration :execrows
INSERT INTO workload_registration
(namespace,name,uid,object,revoked,subject_identity_name,subject_identity_uid)
VALUES ($1,$2,$3,$4,false,$5,$6) ON CONFLICT DO NOTHING;

-- name: UpdateRegistration :execrows
UPDATE workload_registration
SET object=$3, subject_identity_name=$4, subject_identity_uid=$5, revision=revision+1
WHERE uid=$1 AND revision=$2 AND NOT revoked;

-- name: RevokeRegistration :execrows
UPDATE workload_registration SET revoked=true, revision=revision+1
WHERE uid=$1 AND revision=$2 AND NOT revoked;

-- name: LockPhase :one
SELECT phase FROM workload_registration_authority FOR UPDATE;

-- name: CountRegistrations :one
SELECT count(*) FROM workload_registration;

-- name: ActivateAuthority :exec
UPDATE workload_registration_authority SET phase='postgres', epoch=epoch+1, source_revision='';

-- name: RegistrationNames :many
SELECT (namespace || '/' || name)::text AS qualified_name FROM workload_registration
WHERE NOT revoked AND subject_identity_name = $1 AND subject_identity_uid = $2
ORDER BY namespace, name;

-- name: Registrations :many
SELECT uid, revision, object FROM workload_registration
WHERE namespace=$1 AND NOT revoked ORDER BY name;
