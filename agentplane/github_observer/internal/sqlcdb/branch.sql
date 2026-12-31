-- name: BranchObservation :one
SELECT r.full_name, b.repository_name, b.app_id, b.head_sha, b.observed_at, b.checked_at
        FROM github_repository r LEFT JOIN github_branch_observation b
        ON b.repository_id = r.repository_id AND b.branch_name = $2 WHERE r.repository_id = $1;

-- name: CheckBranch :exec
UPDATE github_branch_observation SET checked_at = $3
            WHERE repository_id = $1 AND branch_name = $2;

-- name: HasDelivery :one
SELECT EXISTS (SELECT 1 FROM github_delivery WHERE github_delivery.app_id = $1 AND github_delivery.repository_id = $2 AND github_delivery.installation_id = $3 AND github_delivery.event = 'push'
            AND github_delivery.received_at >= $4 AND
            ((push_ref = sqlc.arg(ref_name)::text AND push_after = sqlc.arg(head_sha)::text)
             OR (fact_proto IS NULL AND github_legacy_projection(fact_json)->>'ref' = sqlc.arg(ref_name)::text
                 AND github_legacy_projection(fact_json)->>'after' = sqlc.arg(head_sha)::text)));

-- name: StoreBranch :exec
INSERT INTO github_branch_observation
        (repository_id, app_id, repository_name, branch_name, head_sha, previous_head_sha, observed_at, checked_at, webhook_seen)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $8)
        ON CONFLICT (repository_id, branch_name) DO UPDATE SET
        version = nextval('github_branch_observation_version'), app_id = EXCLUDED.app_id, repository_name = EXCLUDED.repository_name,
        head_sha = EXCLUDED.head_sha,
        previous_head_sha = EXCLUDED.previous_head_sha, observed_at = EXCLUDED.observed_at, checked_at = EXCLUDED.checked_at,
        webhook_seen = EXCLUDED.webhook_seen;
