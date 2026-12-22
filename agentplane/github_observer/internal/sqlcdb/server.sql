-- name: EventStatus :many
SELECT event,last_success_at,error IS NULL AND (next_attempt IS NULL OR next_attempt>now()) AS healthy
FROM github_commit_refresh WHERE github_commit_refresh.app_id=$1 AND github_commit_refresh.installation_id=$2 AND github_commit_refresh.repository_id=$3 AND github_commit_refresh.subject_key=sqlc.arg(pr_number)::bigint::text AND subject_kind='pull_request'
UNION ALL
SELECT 'review',last_success_at,error IS NULL AND (next_attempt IS NULL OR next_attempt>now())
FROM github_review_refresh WHERE github_review_refresh.app_id=$1 AND github_review_refresh.installation_id=$2 AND github_review_refresh.repository_id=$3 AND github_review_refresh.subject_key=sqlc.arg(pr_number)::bigint::text AND subject_kind='pull_request';

-- name: CurrentChecks :many
SELECT event,entity_key,coalesce(check_name_bytes,''::bytea),coalesce(check_status,commit_state,''),coalesce(check_conclusion,'')
 FROM github_commit_current WHERE github_commit_current.app_id=$1 AND github_commit_current.installation_id=$2 AND github_commit_current.repository_id=$3 AND head_sha=$4
 ORDER BY event,entity_key;

-- name: CurrentReviews :many
SELECT entity_id,reviewer_id,review_state,coalesce(commit_sha,'')
 FROM github_pr_state_current WHERE github_pr_state_current.app_id=$1 AND github_pr_state_current.installation_id=$2 AND github_pr_state_current.repository_id=$3 AND github_pr_state_current.pull_request_number=$4
 AND github_pr_state_current.event='pull_request_review' ORDER BY entity_id;

-- name: BranchSnapshot :one
SELECT r.full_name,u.subject_key,b.head_sha,u.last_success_at,
 (u.error IS NULL AND (u.next_attempt IS NULL OR u.next_attempt>now()))::boolean AS healthy
 FROM subscription s
 JOIN github_repository r ON r.repository_id=s.github_repository_id
 JOIN github_repository_access a ON (a.app_id,a.installation_id,a.repository_id)=(s.github_app_id,s.github_installation_id,r.repository_id)
 JOIN github_installation i ON (i.app_id,i.installation_id,i.generation)=(a.app_id,a.installation_id,a.validated_installation_generation)
 JOIN github_subject u ON (u.repository_id,u.kind,u.subject_key)=(r.repository_id,s.github_subject_kind,s.github_subject_key)

 JOIN github_branch_observation b ON b.repository_id=r.repository_id AND b.app_id=a.app_id AND b.branch_name=u.subject_key
  WHERE s.id=$1 AND s.github_app_id=$2::bigint AND s.expires_at>now() AND a.error IS NULL AND a.valid_until>now()  AND u.kind='branch';

-- name: PRSnapshot :one
SELECT r.full_name,r.repository_id,a.installation_id,p.number,p.head_sha,p.base_sha,p.state,p.mergeability,
 u.last_success_at,(u.error IS NULL AND (u.next_attempt IS NULL OR u.next_attempt>now()))::boolean AS healthy
 FROM subscription s
 JOIN github_repository r ON r.repository_id=s.github_repository_id
 JOIN github_repository_access a ON (a.app_id,a.installation_id,a.repository_id)=(s.github_app_id,s.github_installation_id,r.repository_id)
 JOIN github_installation i ON (i.app_id,i.installation_id,i.generation)=(a.app_id,a.installation_id,a.validated_installation_generation)
 JOIN github_subject u ON (u.repository_id,u.kind,u.subject_key)=(r.repository_id,s.github_subject_kind,s.github_subject_key)

 JOIN github_pull_request p ON p.repository_id=r.repository_id AND p.number::text=u.subject_key
  WHERE s.id=$1 AND s.github_app_id=$2::bigint AND s.expires_at>now() AND a.error IS NULL AND a.valid_until>now()  AND u.kind='pull_request';
