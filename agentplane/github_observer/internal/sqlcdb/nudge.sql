-- name: NudgeRepository :one
SELECT r.repository_id FROM github_repository r
WHERE lower(r.full_name)=lower($1) AND EXISTS (
SELECT 1 FROM subscription s WHERE s.github_app_id=$2 AND s.github_repository_id=r.repository_id
AND s.github_subject_kind=$3 AND s.github_subject_key=$4 AND s.expires_at>now())
ORDER BY r.repository_id DESC LIMIT 1;

-- name: NudgeSubject :execrows
UPDATE github_subject SET next_attempt=now()
 WHERE repository_id=$1 AND kind=$2 AND subject_key=$3 AND error IS NULL AND claim IS NULL AND api_wait_since IS NULL
 AND (next_attempt IS NULL OR next_attempt>now());

-- name: NudgeReview :execrows
UPDATE github_review_refresh SET next_attempt=now()
 WHERE repository_id=$1 AND subject_kind=$2 AND subject_key=$3 AND app_id=$4 AND error IS NULL AND claim IS NULL AND api_wait_since IS NULL
 AND (next_attempt IS NULL OR next_attempt>now());

-- name: NudgeComment :execrows
UPDATE github_comment_refresh SET next_attempt=now()
 WHERE repository_id=$1 AND subject_kind=$2 AND subject_key=$3 AND app_id=$4 AND event=$5 AND error IS NULL AND claim IS NULL AND api_wait_since IS NULL
 AND (next_attempt IS NULL OR next_attempt>now());
