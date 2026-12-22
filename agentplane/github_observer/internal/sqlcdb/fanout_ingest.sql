-- name: CatchUp :one
WITH batch AS (
    SELECT id FROM subscription WHERE subscription.github_app_id = $1
        AND expires_at > now() AND error IS NULL
        AND (id > nullif($2, '')::uuid OR $2 = '')
        AND (claim IS NOT NULL OR next_attempt IS NULL OR next_attempt > now())
    ORDER BY id LIMIT 100 FOR UPDATE
), updated AS (
    UPDATE subscription s SET next_attempt = least(next_attempt, now()), generation = generation + 1,
        due_reason = CASE WHEN next_attempt IS NULL OR next_attempt > now() THEN 'catch_up' ELSE due_reason END,
        due_reason_at = CASE WHEN next_attempt IS NULL OR next_attempt > now() THEN now() ELSE due_reason_at END,
        github_shadow_candidate = NULL FROM batch WHERE s.id = batch.id RETURNING s.id
)
SELECT coalesce((SELECT id::text FROM updated ORDER BY id DESC LIMIT 1), '')::text;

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
