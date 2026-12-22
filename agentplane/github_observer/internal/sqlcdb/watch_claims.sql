-- name: ClaimSource :one
SELECT id, owner_identity_name, owner_identity_uid,
    GREATEST(0, EXTRACT(EPOCH FROM now() - next_attempt))::float8 AS overdue_seconds FROM subscription WHERE expires_at > now() AND next_attempt <= now()
    AND (claim_until IS NULL OR claim_until <= now())
ORDER BY next_attempt LIMIT 1 FOR UPDATE SKIP LOCKED;

-- name: SourceErrorSince :one
SELECT error_since FROM subscription WHERE id = $1 AND error_kind = $2;

-- name: SourceFailed :execrows
UPDATE subscription SET next_attempt = $3, due_reason = $6, due_reason_at = $3,
    error_since = CASE WHEN error_kind IS DISTINCT FROM $4 THEN $2 ELSE error_since END,
    error_kind = $4, error = $5, error_observed_at = $2
WHERE id = $1 AND expires_at > $2;

-- name: SourceDeferred :execrows
UPDATE subscription SET next_attempt = $2, due_reason = $4, due_reason_at = $2 WHERE id = $1 AND generation = $3;

-- name: ReadWatch :one
SELECT s.id, s.creation_proto, s.source_provider, s.expires_at,
    s.last_success_at, s.error, s.error_kind, s.error_since, s.error_observed_at, s.next_attempt FROM subscription s WHERE s.id=$1;

-- name: DueWatch :one
SELECT s.id, s.creation_proto, s.source_provider, s.expires_at,
    s.last_success_at, s.error, s.error_kind, s.error_since, s.error_observed_at, s.next_attempt, s.actions_after_sequence, s.generation, s.github_app_id, s.github_installation_id,
 s.github_repository_id, s.due_reason, (s.due_reason_at IS NOT DISTINCT FROM s.next_attempt)::boolean AS current_reason
FROM subscription s WHERE s.id=$1 AND s.expires_at>now() AND s.next_attempt<=now();

-- name: NextDeadline :one
SELECT greatest(next_attempt,claim_until)::timestamptz FROM subscription WHERE expires_at>now() AND next_attempt IS NOT NULL ORDER BY greatest(next_attempt,claim_until) LIMIT 1;
