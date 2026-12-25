-- name: BranchHead :one
SELECT b.version, b.repository_name, b.branch_name, b.head_sha,
        b.previous_head_sha, b.observed_at, b.webhook_seen
        FROM github_branch_observation b LEFT JOIN github_branch_subscription_checkpoint c ON c.subscription_id = $3
        WHERE b.repository_id = $1 AND b.branch_name = $2 AND b.app_id = $4 AND (c.version IS NULL OR c.version < b.version);

-- name: RecordBranch :exec
INSERT INTO github_branch_subscription_checkpoint (subscription_id, version)
                VALUES ($1, $2) ON CONFLICT (subscription_id) DO UPDATE SET version = GREATEST(github_branch_subscription_checkpoint.version, EXCLUDED.version);
