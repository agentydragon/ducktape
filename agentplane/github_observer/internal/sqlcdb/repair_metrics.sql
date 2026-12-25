-- name: PullRequestState :one
SELECT pr_state FROM github_pr_state_current WHERE github_pr_state_current.app_id = $1 AND github_pr_state_current.installation_id = $2 AND github_pr_state_current.repository_id = $3
            AND github_pr_state_current.pull_request_number = $4 AND github_pr_state_current.event = 'pull_request' AND entity_id = $4;
