-- name: LoadReviewRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at,
    next_attempt, claim, claim_until, api_wait_since
FROM github_review_refresh
WHERE github_review_refresh.app_id = sqlc.arg(app_id)
    AND github_review_refresh.installation_id = sqlc.arg(installation_id)
    AND github_review_refresh.repository_id = sqlc.arg(repository_id)
    AND github_review_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_review_refresh.subject_key = sqlc.arg(subject_key)
    AND (NOT sqlc.arg(require_parent)::boolean OR EXISTS (
        SELECT 1 FROM github_pull_request p WHERE p.repository_id=github_review_refresh.repository_id
        AND p.number::text=github_review_refresh.subject_key));

-- name: DeadlineReviewRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until
    ELSE sqlc.arg(fallback)::timestamptz END::timestamptz
FROM github_review_refresh
WHERE github_review_refresh.app_id = sqlc.arg(app_id)
    AND github_review_refresh.installation_id = sqlc.arg(installation_id)
    AND github_review_refresh.repository_id = sqlc.arg(repository_id)
    AND github_review_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_review_refresh.subject_key = sqlc.arg(subject_key)
    AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailReviewRefresh :exec
UPDATE github_review_refresh SET error_kind=sqlc.arg(failure)::text, error=sqlc.arg(message)::text,
    error_since=sqlc.arg(since)::timestamptz, error_observed_at=sqlc.arg(observed)::timestamptz,
    next_attempt=sqlc.arg(retry_at)::timestamptz
WHERE github_review_refresh.app_id = sqlc.arg(app_id)
    AND github_review_refresh.installation_id = sqlc.arg(installation_id)
    AND github_review_refresh.repository_id = sqlc.arg(repository_id)
    AND github_review_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_review_refresh.subject_key = sqlc.arg(subject_key);

-- name: SettleReviewRefresh :exec
UPDATE github_review_refresh SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,
    error_kind=NULL, error=NULL, error_since=NULL, error_observed_at=NULL, next_attempt=NULL
WHERE github_review_refresh.app_id = sqlc.arg(app_id)
    AND github_review_refresh.installation_id = sqlc.arg(installation_id)
    AND github_review_refresh.repository_id = sqlc.arg(repository_id)
    AND github_review_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_review_refresh.subject_key = sqlc.arg(subject_key);

-- name: WaitReviewRefresh :one
UPDATE github_review_refresh SET claim=NULL, claim_until=least(claim_until,clock_timestamp()),
    api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_review_refresh.app_id = sqlc.arg(app_id)
    AND github_review_refresh.installation_id = sqlc.arg(installation_id)
    AND github_review_refresh.repository_id = sqlc.arg(repository_id)
    AND github_review_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_review_refresh.subject_key = sqlc.arg(subject_key)
    AND claim=sqlc.arg(holder)::uuid
RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitReviewRefresh :one
UPDATE github_review_refresh SET api_wait_since=NULL
WHERE github_review_refresh.app_id = sqlc.arg(app_id)
    AND github_review_refresh.installation_id = sqlc.arg(installation_id)
    AND github_review_refresh.repository_id = sqlc.arg(repository_id)
    AND github_review_refresh.subject_kind = sqlc.arg(subject_kind)
    AND github_review_refresh.subject_key = sqlc.arg(subject_key)
    AND claim=sqlc.arg(holder)::uuid
    AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
    AND (last_success_at IS NULL OR last_success_at<api_wait_since)
RETURNING statement_timestamp()::timestamptz;
