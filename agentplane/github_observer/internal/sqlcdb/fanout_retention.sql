-- name: CleanupPayloads :exec
WITH expired AS (
    SELECT position FROM github_delivery WHERE github_delivery.received_at < $1 AND raw_body IS NOT NULL
    ORDER BY received_at, position LIMIT $2
    FOR UPDATE SKIP LOCKED
)
UPDATE github_delivery d SET raw_body = NULL FROM expired e WHERE d.position = e.position;

-- name: DeleteDeliveries :exec
DELETE FROM github_delivery WHERE position IN (
    SELECT position FROM github_delivery WHERE github_delivery.received_at < $1
    AND NOT EXISTS (SELECT 1 FROM github_delivery_work WHERE delivery_position = github_delivery.position)
    ORDER BY received_at, position LIMIT $2
);

-- name: ClearObservations :exec
DELETE FROM github_subscription_observation WHERE (subscription_id, event, sequence) IN (
                SELECT g.subscription_id, g.event, g.sequence FROM github_subscription_observation g
                WHERE g.created_at < $1
                AND NOT EXISTS (SELECT 1 FROM github_commit_event e WHERE e.event = g.event AND e.sequence = g.sequence)
                AND NOT EXISTS (SELECT 1 FROM github_pr_state_event e WHERE e.event = g.event AND e.sequence = g.sequence)
                AND NOT EXISTS (SELECT 1 FROM github_comment_event e WHERE e.event = g.event AND e.sequence = g.sequence)
                LIMIT $2
            );

-- name: ClearCommits :exec
DELETE FROM github_commit_current WHERE
            (app_id, installation_id, repository_id, head_sha, event, entity_key) IN (
                SELECT c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key
                FROM github_commit_current c WHERE c.observed_at < $1
                AND NOT EXISTS (
                    SELECT 1 FROM subscription s JOIN github_pull_request p
                        ON p.repository_id = s.github_repository_id AND p.number::text = s.github_subject_key
                    WHERE s.github_app_id = c.app_id AND s.github_subject_kind = 'pull_request'
                        AND s.expires_at > now() AND p.head_sha = c.head_sha
                        AND s.github_repository_id = c.repository_id AND s.github_installation_id = c.installation_id)
                ORDER BY c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key LIMIT $2
            );
