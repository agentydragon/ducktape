-- name: ReadRegistration :one
SELECT * FROM workload_registration
WHERE namespace=$1 AND name=$2 AND NOT revoked;

-- name: RegistrationByUID :one
SELECT * FROM workload_registration WHERE uid=$1 AND NOT revoked;

-- name: RegistrationByEnvironment :one
SELECT * FROM workload_registration
WHERE namespace=$1 AND environment_uid=$2 AND NOT revoked;

-- name: RegistrationByIssuedURI :one
SELECT * FROM workload_registration
WHERE uid=(SELECT registration_uid FROM workload_registration_issued_uri WHERE uri=$1)
  AND NOT revoked;

-- name: InsertIssue :execrows
INSERT INTO workload_registration_issued_uri (uri, registration_uid)
VALUES ($1,$2) ON CONFLICT DO NOTHING;

-- name: InsertRegistration :execrows
INSERT INTO workload_registration (
    namespace, name, uid, revoked, generation,
    environment_name, environment_uid, action_box_identity_name, action_box_identity_uid,
    standing_declaration_uid, subject_identity_name, subject_identity_uid, vmi_uid, pod_name, pod_uid
) VALUES (
    @namespace, @name, @uid, false, @generation,
    @environment_name, @environment_uid, @action_box_identity_name, @action_box_identity_uid,
    @standing_declaration_uid, @subject_identity_name, @subject_identity_uid, @vmi_uid, @pod_name, @pod_uid
) ON CONFLICT DO NOTHING;

-- name: UpdateRegistration :execrows
UPDATE workload_registration SET
    revision = revision + 1, generation = @generation,
    subject_identity_name = @subject_identity_name, subject_identity_uid = @subject_identity_uid,
    vmi_uid = @vmi_uid, pod_name = @pod_name, pod_uid = @pod_uid,
    observed_generation = @observed_generation, credential_id = @credential_id, secret_name = @secret_name,
    accepted_pod_uid = @accepted_pod_uid, accepted_vmi_uid = @accepted_vmi_uid,
    ready = @ready, ready_reason = @ready_reason, ready_message = @ready_message
WHERE uid = @uid AND revision = @revision AND NOT revoked;

-- name: RevokeRegistration :execrows
UPDATE workload_registration SET revoked=true, revision=revision+1
WHERE uid=$1 AND revision=$2 AND NOT revoked;

-- name: RegistrationNames :many
SELECT (namespace || '/' || name)::text AS qualified_name FROM workload_registration
WHERE NOT revoked AND subject_identity_uid = $1
ORDER BY namespace, name;

-- name: Registrations :many
SELECT * FROM workload_registration
WHERE namespace=$1 AND NOT revoked ORDER BY name;
