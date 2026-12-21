-- name: CompleteCommitStatuses :exec
UPDATE github_commit_current c SET poll_through_position = $1
                FROM unnest($2::bigint[]) AS seen(id)
                WHERE c.app_id = $3 AND c.installation_id = $4 AND c.repository_id = $5
                    AND c.head_sha = $6 AND c.event = 'check_run' AND c.entity_key = seen.id::text
                    AND c.poll_through_position < $1;

-- name: MarkPRPoll :exec
UPDATE github_pr_state_current SET poll_through_position = $1
        WHERE app_id = $2 AND installation_id = $3 AND repository_id = $4 AND pull_request_number = $5
            AND event = $6 AND entity_id = ANY($7::bigint[]) AND poll_through_position < $1;

-- name: CompleteAccess :execrows
UPDATE github_repository SET full_name = $2 WHERE repository_id = $1;

-- name: ValidateGrant :exec
UPDATE github_repository_access SET last_success_at=sqlc.arg(observed)::timestamptz,api_wait_since=NULL,app_api_wait_since=NULL,error_kind=NULL,error=NULL,error_since=NULL,error_observed_at=NULL,next_attempt=NULL,
checked_at=sqlc.arg(observed),valid_until=sqlc.arg(expires)::timestamptz,validated_installation_generation=sqlc.arg(validated_installation_generation)
WHERE app_id=sqlc.arg(app_id) AND installation_id=sqlc.arg(installation_id) AND repository_id=sqlc.arg(repository_id);
