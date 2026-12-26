-- name: LockExecution :one
SELECT id, state, executor_id, lease_token FROM action_execution WHERE request_id = $1 FOR UPDATE;

-- name: PendingExecutions :many
SELECT request_id FROM action_execution WHERE state = $1 ORDER BY created_at, request_id;

-- name: ClaimExecution :exec
UPDATE action_execution SET state = $2, executor_id = $3, lease_token = $4, lease_expires_at = $5
WHERE request_id = $1;

-- name: RenewLease :exec
UPDATE action_execution SET lease_expires_at = $2 WHERE request_id = $1;

-- name: StartExecution :exec
UPDATE action_execution SET state = $2, started_at = $3 WHERE request_id = $1;

-- name: FinishExecution :exec
UPDATE action_execution
SET state = sqlc.arg(state)::text,
    result = sqlc.narg(result_json)::text::json,
    result_proto = sqlc.narg(result_proto)::bytea, result_field = sqlc.narg(result_field)::text,
    error = sqlc.narg(failure)::bytea,
    completed_at = COALESCE(sqlc.narg(completed_at)::timestamptz, completed_at),
    reconciled_at = COALESCE(sqlc.narg(reconciled_at)::timestamptz, reconciled_at)
WHERE request_id = sqlc.arg(request_id)::uuid;

-- name: ExpiredCandidates :many
SELECT request_id FROM action_execution
WHERE state IN ('dispatching', 'running') AND lease_expires_at < $1 ORDER BY request_id;

-- name: LockExpired :one
SELECT executor_id FROM action_execution
WHERE request_id = $1 AND state IN ('dispatching', 'running') AND lease_expires_at < $2 FOR UPDATE;

-- name: ExpireExecution :exec
UPDATE action_execution
SET state = sqlc.arg(state), error = sqlc.arg(failure)::bytea, completed_at = sqlc.arg(completed_at)
WHERE request_id = sqlc.arg(request_id);

-- name: Heartbeat :one
SELECT heartbeat_at FROM action_executor_heartbeat WHERE executor_id = $1;

-- name: RecordHeartbeat :exec
INSERT INTO action_executor_heartbeat (executor_id, started_at, heartbeat_at) VALUES ($1, $2, $2)
ON CONFLICT (executor_id) DO UPDATE SET heartbeat_at = EXCLUDED.heartbeat_at;

-- name: CancelExecution :exec
UPDATE action_execution SET state = $2, completed_at = $3 WHERE request_id = $1;

-- name: InsertDecision :exec
INSERT INTO action_decision (id, request_id, verdict, provider, operator_issuer, operator_subject,
    decision_note, reason_code, reason_description, policy_evidence_proto, idempotency_key, decided_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- name: CreateExecution :exec
INSERT INTO action_execution (id, request_id, state, created_at) VALUES ($1, $2, $3, $4);

-- name: DecisionByKey :one
SELECT request_id, verdict FROM action_decision
WHERE provider = $1 AND operator_issuer = $2 AND operator_subject = $3 AND idempotency_key = $4;

-- name: LastExecutionStarts :many
SELECT r.action_group, r.caller_identity_uid::text AS caller_identity_uid, (r.arguments->>'name')::text AS name,
    max(e.started_at)::timestamptz AS started_at
FROM action_request r JOIN action_execution e ON e.request_id = r.id
WHERE r.action_group = ANY(sqlc.arg(action_groups)::text[]) AND r.action_name = sqlc.arg(action_name)::text
    AND r.caller_identity_uid IS NOT NULL AND e.started_at IS NOT NULL AND r.arguments->>'name' IS NOT NULL
GROUP BY r.action_group, r.caller_identity_uid, r.arguments->>'name';
