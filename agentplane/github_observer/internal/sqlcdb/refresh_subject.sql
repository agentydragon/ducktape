-- name: LoadSubjectRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at,
    next_attempt, claim, claim_until, api_wait_since
FROM github_subject
WHERE github_subject.repository_id = sqlc.arg(repository_id)
    AND github_subject.kind = sqlc.arg(kind)
    AND github_subject.subject_key = sqlc.arg(subject_key);

-- name: DeadlineSubjectRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until
    ELSE sqlc.arg(fallback)::timestamptz END::timestamptz
FROM github_subject
WHERE github_subject.repository_id = sqlc.arg(repository_id)
    AND github_subject.kind = sqlc.arg(kind)
    AND github_subject.subject_key = sqlc.arg(subject_key)
    AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailSubjectRefresh :exec
UPDATE github_subject SET error_kind=sqlc.arg(failure)::text, error=sqlc.arg(message)::text,
    error_since=sqlc.arg(since)::timestamptz, error_observed_at=sqlc.arg(observed)::timestamptz,
    next_attempt=sqlc.arg(retry_at)::timestamptz
WHERE github_subject.repository_id = sqlc.arg(repository_id)
    AND github_subject.kind = sqlc.arg(kind)
    AND github_subject.subject_key = sqlc.arg(subject_key);

-- name: SettleSubjectRefresh :exec
UPDATE github_subject SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,
    error_kind=NULL, error=NULL, error_since=NULL, error_observed_at=NULL, next_attempt=NULL
WHERE github_subject.repository_id = sqlc.arg(repository_id)
    AND github_subject.kind = sqlc.arg(kind)
    AND github_subject.subject_key = sqlc.arg(subject_key);

-- name: WaitSubjectRefresh :one
UPDATE github_subject SET claim=NULL, claim_until=least(claim_until,clock_timestamp()),
    api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_subject.repository_id = sqlc.arg(repository_id)
    AND github_subject.kind = sqlc.arg(kind)
    AND github_subject.subject_key = sqlc.arg(subject_key)
    AND claim=sqlc.arg(holder)::uuid
RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitSubjectRefresh :one
UPDATE github_subject SET api_wait_since=NULL
WHERE github_subject.repository_id = sqlc.arg(repository_id)
    AND github_subject.kind = sqlc.arg(kind)
    AND github_subject.subject_key = sqlc.arg(subject_key)
    AND claim=sqlc.arg(holder)::uuid
    AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
    AND (last_success_at IS NULL OR last_success_at<api_wait_since)
RETURNING statement_timestamp()::timestamptz;
