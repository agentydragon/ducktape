-- name: ScheduleSource :exec
UPDATE subscription SET next_attempt = $2, due_reason = $3, due_reason_at = $2 WHERE id = $1;

-- name: GitHubSucceeded :exec
UPDATE subscription SET next_attempt = $2, due_reason = $6, due_reason_at = $2, last_success_at = $3, error_kind = NULL, error = NULL,
    error_since = NULL, error_observed_at = NULL, github_ci_events = $5,
    github_shadow_candidate = CASE WHEN NOT $4 THEN github_shadow_candidate END
WHERE id = $1;
