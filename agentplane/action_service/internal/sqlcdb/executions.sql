-- name: LockExecution :one
SELECT id, state, executor_id, lease_token FROM action_execution WHERE request_id = $1 FOR UPDATE;

-- name: PendingExecutions :many
SELECT request_id FROM action_execution WHERE state = $1 ORDER BY created_at, request_id;

-- name: ClaimExecution :exec
UPDATE action_execution SET state = $2, executor_id = $3, lease_token = $4,
    lease_expires_at = clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::float8)
WHERE request_id = $1;

-- name: RenewLease :exec
UPDATE action_execution SET lease_expires_at = clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::float8)
WHERE request_id = $1;

-- name: StartExecution :exec
UPDATE action_execution SET state = $2, started_at = $3 WHERE request_id = $1;

-- name: FinishExecution :exec
UPDATE action_execution
SET state = sqlc.arg(state)::text,
    result_format = sqlc.arg(result_format),
    result = sqlc.narg(result_json)::text::json,
    error = sqlc.narg(failure)::bytea,
    completed_at = COALESCE(sqlc.narg(completed_at)::timestamptz, completed_at),
    reconciled_at = COALESCE(sqlc.narg(reconciled_at)::timestamptz, reconciled_at)
WHERE request_id = sqlc.arg(request_id)::uuid;

-- name: ExpiredCandidates :many
SELECT request_id FROM action_execution
WHERE state IN ('dispatching', 'running') AND lease_expires_at < statement_timestamp() ORDER BY request_id;

-- name: LockExpired :one
-- A renewal can commit while the sweep waits. Compare the locked deadline.
WITH locked AS MATERIALIZED (
    SELECT executor_id, lease_expires_at FROM action_execution
    WHERE request_id = $1 AND state IN ('dispatching', 'running') FOR UPDATE
)
SELECT executor_id FROM locked WHERE lease_expires_at < clock_timestamp();

-- name: ExpireExecution :exec
UPDATE action_execution
SET state = sqlc.arg(state), error = sqlc.arg(failure)::bytea, completed_at = sqlc.arg(completed_at)
WHERE request_id = sqlc.arg(request_id);

-- name: ExecutorHealthy :one
SELECT EXISTS (SELECT FROM action_executor_heartbeat WHERE executor_id = $1
    AND heartbeat_at >= statement_timestamp() - make_interval(secs => sqlc.arg(health_seconds)::float8));

-- name: RecordHeartbeat :exec
INSERT INTO action_executor_heartbeat (executor_id, started_at, heartbeat_at)
VALUES ($1, statement_timestamp(), statement_timestamp())
ON CONFLICT (executor_id) DO UPDATE SET heartbeat_at = clock_timestamp();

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
