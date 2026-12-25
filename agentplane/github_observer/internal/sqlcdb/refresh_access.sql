-- name: LoadAccessRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at,
    next_attempt, claim, claim_until, api_wait_since, app_api_wait_since, validated_installation_generation, checked_at, valid_until,
    (SELECT i.generation FROM github_installation i
     WHERE i.app_id = github_repository_access.app_id
       AND i.installation_id = github_repository_access.installation_id) AS installation_generation
FROM github_repository_access
WHERE github_repository_access.app_id = sqlc.arg(app_id)
    AND github_repository_access.installation_id = sqlc.arg(installation_id)
    AND github_repository_access.repository_id = sqlc.arg(repository_id);

-- name: DeadlineAccessRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until
    ELSE sqlc.arg(fallback)::timestamptz END::timestamptz
FROM github_repository_access
WHERE github_repository_access.app_id = sqlc.arg(app_id)
    AND github_repository_access.installation_id = sqlc.arg(installation_id)
    AND github_repository_access.repository_id = sqlc.arg(repository_id)
    AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailAccessRefresh :exec
UPDATE github_repository_access SET error_kind=sqlc.arg(failure)::text, error=sqlc.arg(message)::text,
    error_since=sqlc.arg(since)::timestamptz, error_observed_at=sqlc.arg(observed)::timestamptz,
    next_attempt=sqlc.arg(retry_at)::timestamptz, valid_until=NULL, checked_at=sqlc.arg(observed)
WHERE github_repository_access.app_id = sqlc.arg(app_id)
    AND github_repository_access.installation_id = sqlc.arg(installation_id)
    AND github_repository_access.repository_id = sqlc.arg(repository_id);

-- name: WaitAccessRefresh :one
UPDATE github_repository_access SET claim=NULL, claim_until=least(claim_until,clock_timestamp()),
    api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_repository_access.app_id = sqlc.arg(app_id)
    AND github_repository_access.installation_id = sqlc.arg(installation_id)
    AND github_repository_access.repository_id = sqlc.arg(repository_id)
    AND claim=sqlc.arg(holder)::uuid
RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitAccessRefresh :one
UPDATE github_repository_access SET api_wait_since=NULL
WHERE github_repository_access.app_id = sqlc.arg(app_id)
    AND github_repository_access.installation_id = sqlc.arg(installation_id)
    AND github_repository_access.repository_id = sqlc.arg(repository_id)
    AND claim=sqlc.arg(holder)::uuid
    AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
    AND (last_success_at IS NULL OR last_success_at<api_wait_since)
RETURNING statement_timestamp()::timestamptz;

-- name: WaitAccessRefreshApp :one
UPDATE github_repository_access SET claim=NULL, claim_until=least(claim_until,clock_timestamp()),
    app_api_wait_since=CASE WHEN app_api_wait_since IS NULL OR app_api_wait_since<=last_success_at THEN clock_timestamp() ELSE app_api_wait_since END
WHERE github_repository_access.app_id = sqlc.arg(app_id)
    AND github_repository_access.installation_id = sqlc.arg(installation_id)
    AND github_repository_access.repository_id = sqlc.arg(repository_id)
    AND claim=sqlc.arg(holder)::uuid
RETURNING extract(epoch FROM clock_timestamp()-app_api_wait_since)::float8;

-- name: AdmitAccessRefreshApp :one
UPDATE github_repository_access SET app_api_wait_since=NULL
WHERE github_repository_access.app_id = sqlc.arg(app_id)
    AND github_repository_access.installation_id = sqlc.arg(installation_id)
    AND github_repository_access.repository_id = sqlc.arg(repository_id)
    AND claim=sqlc.arg(holder)::uuid
    AND claim_until>clock_timestamp() AND app_api_wait_since=sqlc.arg(since)::timestamptz
    AND (last_success_at IS NULL OR last_success_at<app_api_wait_since)
RETURNING statement_timestamp()::timestamptz;
