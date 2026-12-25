-- name: TakeRequest :one
INSERT INTO github_pr_api_budget AS budget (app_id, installation_id, request_clock)
VALUES ($1, $2, clock_timestamp() + make_interval(secs => sqlc.arg(spacing_seconds)))
ON CONFLICT (app_id, installation_id) DO UPDATE
SET request_clock = greatest(budget.request_clock, clock_timestamp()) + make_interval(secs => sqlc.arg(spacing_seconds))
WHERE (budget.blocked_until IS NULL OR budget.blocked_until <= clock_timestamp())
  AND (sqlc.arg(continuation) OR budget.request_clock IS NULL OR budget.request_clock <= clock_timestamp() + make_interval(secs => sqlc.arg(credit_seconds)))
RETURNING request_clock;

-- name: BudgetDeadline :one
SELECT greatest(blocked_until, CASE WHEN NOT sqlc.arg(continuation)::boolean THEN request_clock - make_interval(secs => $3) END, clock_timestamp())::timestamptz AS deadline,
       coalesce(blocked_until > clock_timestamp(), false)::boolean AS blocked
FROM github_pr_api_budget WHERE github_pr_api_budget.app_id = $1 AND github_pr_api_budget.installation_id = $2;

-- name: BlockRequests :exec
INSERT INTO github_pr_api_budget AS budget (app_id, installation_id, blocked_until)
VALUES ($1, $2, $3)
ON CONFLICT (app_id, installation_id) DO UPDATE
SET blocked_until = greatest(budget.blocked_until, EXCLUDED.blocked_until);

-- name: BudgetLag :one
SELECT greatest(0, coalesce(extract(epoch FROM max(request_clock) - clock_timestamp()), 0))::float8
FROM github_pr_api_budget WHERE github_pr_api_budget.app_id = $1;
