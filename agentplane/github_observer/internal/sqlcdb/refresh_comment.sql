-- name: LoadCommentRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at,
    next_attempt, claim, claim_until, api_wait_since
FROM github_comment_refresh
WHERE github_comment_refresh.app_id = sqlc.arg(app_id)
    AND github_comment_refresh.installation_id = sqlc.arg(installation_id)
    AND github_comment_refresh.repository_id = sqlc.arg(repository_id)
    AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_comment_refresh.subject_key = sqlc.arg(subject_key)
    AND github_comment_refresh.event = sqlc.arg(event)
    AND (NOT sqlc.arg(require_parent)::boolean OR EXISTS (
        SELECT 1 FROM github_pull_request p WHERE p.repository_id=github_comment_refresh.repository_id
        AND p.number::text=github_comment_refresh.subject_key));

-- name: DeadlineCommentRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until
    ELSE sqlc.arg(fallback)::timestamptz END::timestamptz
FROM github_comment_refresh
WHERE github_comment_refresh.app_id = sqlc.arg(app_id)
    AND github_comment_refresh.installation_id = sqlc.arg(installation_id)
    AND github_comment_refresh.repository_id = sqlc.arg(repository_id)
    AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_comment_refresh.subject_key = sqlc.arg(subject_key)
    AND github_comment_refresh.event = sqlc.arg(event)
    AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailCommentRefresh :exec
UPDATE github_comment_refresh SET error_kind=sqlc.arg(failure)::text, error=sqlc.arg(message)::text,
    error_since=sqlc.arg(since)::timestamptz, error_observed_at=sqlc.arg(observed)::timestamptz,
    next_attempt=sqlc.arg(retry_at)::timestamptz
WHERE github_comment_refresh.app_id = sqlc.arg(app_id)
    AND github_comment_refresh.installation_id = sqlc.arg(installation_id)
    AND github_comment_refresh.repository_id = sqlc.arg(repository_id)
    AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_comment_refresh.subject_key = sqlc.arg(subject_key)
    AND github_comment_refresh.event = sqlc.arg(event);

-- name: SettleCommentRefresh :exec
UPDATE github_comment_refresh SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,
    error_kind=NULL, error=NULL, error_since=NULL, error_observed_at=NULL, next_attempt=NULL
WHERE github_comment_refresh.app_id = sqlc.arg(app_id)
    AND github_comment_refresh.installation_id = sqlc.arg(installation_id)
    AND github_comment_refresh.repository_id = sqlc.arg(repository_id)
    AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_comment_refresh.subject_key = sqlc.arg(subject_key)
    AND github_comment_refresh.event = sqlc.arg(event);

-- name: WaitCommentRefresh :one
UPDATE github_comment_refresh SET claim=NULL, claim_until=least(claim_until,clock_timestamp()),
    api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_comment_refresh.app_id = sqlc.arg(app_id)
    AND github_comment_refresh.installation_id = sqlc.arg(installation_id)
    AND github_comment_refresh.repository_id = sqlc.arg(repository_id)
    AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_comment_refresh.subject_key = sqlc.arg(subject_key)
    AND github_comment_refresh.event = sqlc.arg(event)
    AND claim=sqlc.arg(holder)::uuid
RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitCommentRefresh :one
UPDATE github_comment_refresh SET api_wait_since=NULL
WHERE github_comment_refresh.app_id = sqlc.arg(app_id)
    AND github_comment_refresh.installation_id = sqlc.arg(installation_id)
    AND github_comment_refresh.repository_id = sqlc.arg(repository_id)
    AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_comment_refresh.subject_key = sqlc.arg(subject_key)
    AND github_comment_refresh.event = sqlc.arg(event)
    AND claim=sqlc.arg(holder)::uuid
    AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
    AND (last_success_at IS NULL OR last_success_at<api_wait_since)
RETURNING statement_timestamp()::timestamptz;
