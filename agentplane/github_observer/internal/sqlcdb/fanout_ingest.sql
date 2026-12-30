-- name: ScheduleBranches :execrows
WITH due AS (
        SELECT id FROM subscription WHERE github_subject_kind = 'branch'
        AND expires_at > now() AND next_attempt IS NULL AND error IS NULL
        AND (last_success_at IS NULL OR last_success_at <= $1::timestamptz)
        ORDER BY last_success_at NULLS FIRST, id LIMIT 100 FOR UPDATE SKIP LOCKED
    ) UPDATE subscription SET next_attempt = now(), due_reason = 'repair', due_reason_at = now()
    FROM due WHERE subscription.id = due.id;

-- name: SchedulePullRequests :execrows
WITH idle AS (
        SELECT id FROM subscription WHERE github_app_id = $1::bigint AND github_subject_kind = 'pull_request'
            AND expires_at > now() AND next_attempt IS NULL AND error IS NULL
            AND (claim_until IS NULL OR claim_until <= now())
        ORDER BY last_success_at NULLS FIRST, id LIMIT 100 FOR UPDATE SKIP LOCKED
    ), spread AS (SELECT id, now() + make_interval(secs => random() * $2::float8) AS at FROM idle)
    UPDATE subscription SET next_attempt = spread.at, due_reason = 'repair', due_reason_at = spread.at
    FROM spread WHERE subscription.id = spread.id;

-- name: DeleteOldMergeability :exec
DELETE FROM github_mergeability_event WHERE sequence IN (SELECT sequence FROM github_mergeability_event WHERE created_at < $1::timestamptz ORDER BY created_at,sequence LIMIT $2);

-- name: DeleteOldCommit :exec
DELETE FROM github_commit_event WHERE sequence IN (SELECT sequence FROM github_commit_event WHERE created_at < $1::timestamptz ORDER BY created_at,sequence LIMIT $2);

-- name: DeleteOldPRState :exec
DELETE FROM github_pr_state_event WHERE sequence IN (SELECT sequence FROM github_pr_state_event WHERE created_at < $1::timestamptz ORDER BY created_at,sequence LIMIT $2);

-- name: DeleteOldComment :exec
DELETE FROM github_comment_event WHERE sequence IN (SELECT sequence FROM github_comment_event WHERE created_at < $1::timestamptz ORDER BY created_at,sequence LIMIT $2);
