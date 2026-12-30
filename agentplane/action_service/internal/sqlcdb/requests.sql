-- name: GetRequest :one
SELECT * FROM action_request WHERE id = $1;

-- name: LockRequest :one
SELECT * FROM action_request WHERE id = $1 FOR UPDATE;

-- name: Decisions :many
SELECT request_id, id, verdict, provider, operator_issuer, operator_subject, decision_note, reason_code,
    reason_description, policy_evidence_proto, idempotency_key, decided_at
FROM action_decision WHERE request_id = ANY($1::uuid[]);

-- name: Executions :many
SELECT request_id, id, state, result, error, created_at, started_at, completed_at, reconciled_at
FROM action_execution WHERE request_id = ANY($1::uuid[]);

-- name: AdvanceRequest :exec
UPDATE action_request SET state = $2, version = $3, updated_at = $4, history_at = $5 WHERE id = $1;

-- name: AppendEvent :exec
INSERT INTO action_event (request_id, sequence, state, at, actor_proto)
VALUES ($1, $2, $3, $4, $5);

-- name: SubmitAccount :one
INSERT INTO action_request (id, idempotency_key, action_group, action_name, arguments, title,
    description, caller_namespace, caller_name, caller_uid, caller_identity_name, caller_identity_uid,
    state, version, created_at, updated_at, delegation_actor_proto, provenance_session_id,
    provenance_connection_id, provenance_connection_grant_id, execution_profile_proto, presentation_contract, presentation_binding_id, rpc_method)
VALUES (sqlc.arg(id), sqlc.arg(idempotency_key), sqlc.arg(action_group), sqlc.arg(action_name), sqlc.arg(arguments)::json,
    sqlc.arg(title), sqlc.arg(description), sqlc.arg(caller_namespace), sqlc.arg(caller_name), sqlc.arg(caller_uid),
    sqlc.arg(caller_identity_name), sqlc.arg(caller_identity_uid), 'decision_pending', 1, sqlc.arg(created_at), sqlc.arg(created_at),
    sqlc.arg(delegation_actor_proto), sqlc.arg(provenance_session_id),
    sqlc.arg(provenance_connection_id), sqlc.arg(provenance_connection_grant_id),
    sqlc.narg(profile)::bytea, sqlc.arg(presentation_contract), sqlc.arg(presentation_binding_id), sqlc.arg(rpc_method))
ON CONFLICT (caller_namespace, caller_name, idempotency_key) DO NOTHING
RETURNING *;

-- name: SubmitIdentity :one
INSERT INTO action_request (id, idempotency_key, action_group, action_name, arguments, title,
    description, caller_namespace, caller_name, caller_uid, caller_identity_name, caller_identity_uid,
    state, version, created_at, updated_at, delegation_actor_proto, provenance_session_id,
    provenance_connection_id, provenance_connection_grant_id, execution_profile_proto, presentation_contract, presentation_binding_id, rpc_method)
VALUES (sqlc.arg(id), sqlc.arg(idempotency_key), sqlc.arg(action_group), sqlc.arg(action_name), sqlc.arg(arguments)::json,
    sqlc.arg(title), sqlc.arg(description), sqlc.arg(caller_namespace), sqlc.arg(caller_name), sqlc.arg(caller_uid),
    sqlc.arg(caller_identity_name), sqlc.arg(caller_identity_uid), 'decision_pending', 1, sqlc.arg(created_at), sqlc.arg(created_at),
    sqlc.arg(delegation_actor_proto), sqlc.arg(provenance_session_id),
    sqlc.arg(provenance_connection_id), sqlc.arg(provenance_connection_grant_id),
    sqlc.narg(profile)::bytea, sqlc.arg(presentation_contract), sqlc.arg(presentation_binding_id), sqlc.arg(rpc_method))
ON CONFLICT (caller_identity_uid, idempotency_key) DO NOTHING
RETURNING *;

-- ListRequests and ListRequestsLeftPending share their filters and differ in order and cursor.
-- name: ListRequests :many
SELECT * FROM action_request
WHERE (sqlc.arg(unrestricted)::boolean
    OR (caller_namespace = sqlc.narg(namespace)::text AND caller_name = sqlc.narg(account)::text)
    OR (caller_identity_uid = sqlc.narg(identity_uid)::text))
AND (cardinality(sqlc.arg(states)::text[]) = 0 OR state = ANY(sqlc.arg(states)::text[]))
AND (sqlc.narg(key_filter)::text IS NULL OR idempotency_key = sqlc.narg(key_filter)::text)
AND (cardinality(sqlc.arg(caller_identity_uids)::text[]) = 0
    OR caller_identity_uid = ANY(sqlc.arg(caller_identity_uids)::text[]))
AND (sqlc.narg(action_group)::text IS NULL OR action_group = sqlc.narg(action_group)::text)
AND (sqlc.narg(action_name)::text IS NULL OR action_name = sqlc.narg(action_name)::text)
AND (sqlc.narg(created_since)::timestamptz IS NULL OR created_at >= sqlc.narg(created_since)::timestamptz)
AND (sqlc.narg(created_before)::timestamptz IS NULL OR created_at < sqlc.narg(created_before)::timestamptz)
AND (NOT sqlc.arg(exclude_policy_allowed)::boolean OR NOT EXISTS (
    SELECT 1 FROM action_decision d WHERE d.request_id = action_request.id
        AND d.verdict = 'allow' AND d.operator_issuer IS NULL
))
AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::bigint;

-- name: ListRequestsLeftPending :many
SELECT * FROM action_request
WHERE (sqlc.arg(unrestricted)::boolean
    OR (caller_namespace = sqlc.narg(namespace)::text AND caller_name = sqlc.narg(account)::text)
    OR (caller_identity_uid = sqlc.narg(identity_uid)::text))
AND (cardinality(sqlc.arg(states)::text[]) = 0 OR state = ANY(sqlc.arg(states)::text[]))
AND (sqlc.narg(key_filter)::text IS NULL OR idempotency_key = sqlc.narg(key_filter)::text)
AND (cardinality(sqlc.arg(caller_identity_uids)::text[]) = 0
    OR caller_identity_uid = ANY(sqlc.arg(caller_identity_uids)::text[]))
AND (sqlc.narg(action_group)::text IS NULL OR action_group = sqlc.narg(action_group)::text)
AND (sqlc.narg(action_name)::text IS NULL OR action_name = sqlc.narg(action_name)::text)
AND (sqlc.narg(created_since)::timestamptz IS NULL OR created_at >= sqlc.narg(created_since)::timestamptz)
AND (sqlc.narg(created_before)::timestamptz IS NULL OR created_at < sqlc.narg(created_before)::timestamptz)
AND (NOT sqlc.arg(exclude_policy_allowed)::boolean OR NOT EXISTS (
    SELECT 1 FROM action_decision d WHERE d.request_id = action_request.id
        AND d.verdict = 'allow' AND d.operator_issuer IS NULL
))
AND history_at IS NOT NULL
AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (history_at, id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY history_at DESC, id DESC
LIMIT sqlc.arg(page_size)::bigint;

-- name: Versions :many
SELECT id, version FROM action_request
WHERE (sqlc.arg(unrestricted)::boolean
    OR (caller_namespace = sqlc.narg(namespace)::text AND caller_name = sqlc.narg(account)::text)
    OR (caller_identity_uid = sqlc.narg(identity_uid)::text))
AND (cardinality(sqlc.arg(states)::text[]) = 0 OR state = ANY(sqlc.arg(states)::text[]));

-- name: FindRequests :many
SELECT * FROM action_request
WHERE (sqlc.arg(unrestricted)::boolean
    OR (caller_namespace = sqlc.narg(namespace)::text AND caller_name = sqlc.narg(account)::text)
    OR (caller_identity_uid = sqlc.narg(identity_uid)::text))
AND id = ANY(sqlc.arg(ids)::uuid[]);

-- name: History :many
SELECT * FROM action_request
WHERE (sqlc.arg(unrestricted)::boolean
    OR (caller_namespace = sqlc.narg(namespace)::text AND caller_name = sqlc.narg(account)::text)
    OR (caller_identity_uid = sqlc.narg(identity_uid)::text))
AND history_at IS NOT NULL
AND (NOT sqlc.arg(exclude_auto_allowed)::boolean OR NOT EXISTS (
    SELECT 1 FROM action_decision d WHERE d.request_id = action_request.id
        AND d.verdict = 'allow' AND d.operator_issuer IS NULL
))
AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (history_at, id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY history_at DESC, id DESC
LIMIT sqlc.arg(page_size)::bigint;

-- name: Events :many
SELECT sequence, state, at, actor_proto FROM action_event WHERE request_id = sqlc.arg(request_id) AND sequence > sqlc.arg(sequence)
            ORDER BY sequence LIMIT NULLIF(sqlc.arg(page_size)::bigint, 0);

-- name: Approvals :many
SELECT * FROM action_request
WHERE state = sqlc.arg(state) OR id = ANY(sqlc.arg(ids)::uuid[]) ORDER BY created_at, id;
