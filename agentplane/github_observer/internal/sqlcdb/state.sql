-- name: LockGitHub :exec
SELECT pg_advisory_xact_lock($1);

-- name: AddRevision :execrows
INSERT INTO github_subject_revision (repository_id, kind, subject_key, sha)
VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: LastDelivery :one
SELECT coalesce(max(delivery_position), 0)::bigint FROM github_delivery_work;

-- name: LoadAccessRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at, next_attempt,
    claim, claim_until, api_wait_since, app_api_wait_since, validated_installation_generation, checked_at, valid_until,
    (SELECT i.generation FROM github_installation i
     WHERE i.app_id = github_repository_access.app_id AND i.installation_id = github_repository_access.installation_id) AS installation_generation FROM github_repository_access WHERE github_repository_access.app_id = sqlc.arg(app_id) AND github_repository_access.installation_id = sqlc.arg(installation_id) AND github_repository_access.repository_id = sqlc.arg(repository_id);

-- name: DeadlineAccessRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until ELSE sqlc.arg(fallback)::timestamptz END::timestamptz FROM github_repository_access WHERE github_repository_access.app_id = sqlc.arg(app_id) AND github_repository_access.installation_id = sqlc.arg(installation_id) AND github_repository_access.repository_id = sqlc.arg(repository_id) AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailAccessRefresh :exec
UPDATE github_repository_access SET error_kind=sqlc.arg(failure)::text,error=sqlc.arg(message)::text,
error_since=sqlc.arg(since)::timestamptz,error_observed_at=sqlc.arg(observed)::timestamptz,next_attempt=sqlc.arg(retry_at)::timestamptz,valid_until=NULL,checked_at=sqlc.arg(observed) WHERE github_repository_access.app_id = sqlc.arg(app_id) AND github_repository_access.installation_id = sqlc.arg(installation_id) AND github_repository_access.repository_id = sqlc.arg(repository_id);

-- name: WaitAccessRefresh :one
UPDATE github_repository_access SET claim=NULL,claim_until=least(claim_until,clock_timestamp()),
api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_repository_access.app_id = sqlc.arg(app_id) AND github_repository_access.installation_id = sqlc.arg(installation_id) AND github_repository_access.repository_id = sqlc.arg(repository_id) AND claim=sqlc.arg(holder)::uuid RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: WaitAccessRefreshApp :one
UPDATE github_repository_access SET claim=NULL,claim_until=least(claim_until,clock_timestamp()),
app_api_wait_since=CASE WHEN app_api_wait_since IS NULL OR app_api_wait_since<=last_success_at THEN clock_timestamp() ELSE app_api_wait_since END
WHERE github_repository_access.app_id = sqlc.arg(app_id) AND github_repository_access.installation_id = sqlc.arg(installation_id) AND github_repository_access.repository_id = sqlc.arg(repository_id) AND claim=sqlc.arg(holder)::uuid RETURNING extract(epoch FROM clock_timestamp()-app_api_wait_since)::float8;

-- name: AdmitAccessRefresh :one
UPDATE github_repository_access SET api_wait_since=NULL WHERE github_repository_access.app_id = sqlc.arg(app_id) AND github_repository_access.installation_id = sqlc.arg(installation_id) AND github_repository_access.repository_id = sqlc.arg(repository_id) AND claim=sqlc.arg(holder)::uuid
AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
AND (last_success_at IS NULL OR last_success_at<api_wait_since) RETURNING statement_timestamp()::timestamptz;

-- name: AdmitAccessRefreshApp :one
UPDATE github_repository_access SET app_api_wait_since=NULL WHERE github_repository_access.app_id = sqlc.arg(app_id) AND github_repository_access.installation_id = sqlc.arg(installation_id) AND github_repository_access.repository_id = sqlc.arg(repository_id) AND claim=sqlc.arg(holder)::uuid
AND claim_until>clock_timestamp() AND app_api_wait_since=sqlc.arg(since)::timestamptz
AND (last_success_at IS NULL OR last_success_at<app_api_wait_since) RETURNING statement_timestamp()::timestamptz;

-- name: LoadSubjectRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at, next_attempt,
    claim, claim_until, api_wait_since FROM github_subject WHERE github_subject.repository_id = sqlc.arg(repository_id) AND github_subject.kind = sqlc.arg(kind) AND github_subject.subject_key = sqlc.arg(subject_key);

-- name: DeadlineSubjectRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until ELSE sqlc.arg(fallback)::timestamptz END::timestamptz FROM github_subject WHERE github_subject.repository_id = sqlc.arg(repository_id) AND github_subject.kind = sqlc.arg(kind) AND github_subject.subject_key = sqlc.arg(subject_key) AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailSubjectRefresh :exec
UPDATE github_subject SET error_kind=sqlc.arg(failure)::text,error=sqlc.arg(message)::text,
error_since=sqlc.arg(since)::timestamptz,error_observed_at=sqlc.arg(observed)::timestamptz,next_attempt=sqlc.arg(retry_at)::timestamptz WHERE github_subject.repository_id = sqlc.arg(repository_id) AND github_subject.kind = sqlc.arg(kind) AND github_subject.subject_key = sqlc.arg(subject_key);

-- name: SettleSubjectRefresh :exec
UPDATE github_subject SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,error_kind=NULL,error=NULL,error_since=NULL,error_observed_at=NULL,next_attempt=NULL WHERE github_subject.repository_id = sqlc.arg(repository_id) AND github_subject.kind = sqlc.arg(kind) AND github_subject.subject_key = sqlc.arg(subject_key);

-- name: WaitSubjectRefresh :one
UPDATE github_subject SET claim=NULL,claim_until=least(claim_until,clock_timestamp()),
api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_subject.repository_id = sqlc.arg(repository_id) AND github_subject.kind = sqlc.arg(kind) AND github_subject.subject_key = sqlc.arg(subject_key) AND claim=sqlc.arg(holder)::uuid RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitSubjectRefresh :one
UPDATE github_subject SET api_wait_since=NULL WHERE github_subject.repository_id = sqlc.arg(repository_id) AND github_subject.kind = sqlc.arg(kind) AND github_subject.subject_key = sqlc.arg(subject_key) AND claim=sqlc.arg(holder)::uuid
AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
AND (last_success_at IS NULL OR last_success_at<api_wait_since) RETURNING statement_timestamp()::timestamptz;

-- name: LoadReviewRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at, next_attempt,
    claim, claim_until, api_wait_since FROM github_review_refresh WHERE github_review_refresh.app_id = sqlc.arg(app_id) AND github_review_refresh.installation_id = sqlc.arg(installation_id) AND github_review_refresh.repository_id = sqlc.arg(repository_id) AND github_review_refresh.subject_kind = sqlc.arg(subject_kind) AND github_review_refresh.subject_key = sqlc.arg(subject_key)
AND (NOT sqlc.arg(require_parent)::boolean OR EXISTS (SELECT 1 FROM github_pull_request p WHERE p.repository_id=github_review_refresh.repository_id AND p.number::text=github_review_refresh.subject_key));

-- name: DeadlineReviewRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until ELSE sqlc.arg(fallback)::timestamptz END::timestamptz FROM github_review_refresh WHERE github_review_refresh.app_id = sqlc.arg(app_id) AND github_review_refresh.installation_id = sqlc.arg(installation_id) AND github_review_refresh.repository_id = sqlc.arg(repository_id) AND github_review_refresh.subject_kind = sqlc.arg(subject_kind) AND github_review_refresh.subject_key = sqlc.arg(subject_key) AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailReviewRefresh :exec
UPDATE github_review_refresh SET error_kind=sqlc.arg(failure)::text,error=sqlc.arg(message)::text,
error_since=sqlc.arg(since)::timestamptz,error_observed_at=sqlc.arg(observed)::timestamptz,next_attempt=sqlc.arg(retry_at)::timestamptz WHERE github_review_refresh.app_id = sqlc.arg(app_id) AND github_review_refresh.installation_id = sqlc.arg(installation_id) AND github_review_refresh.repository_id = sqlc.arg(repository_id) AND github_review_refresh.subject_kind = sqlc.arg(subject_kind) AND github_review_refresh.subject_key = sqlc.arg(subject_key);

-- name: SettleReviewRefresh :exec
UPDATE github_review_refresh SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,error_kind=NULL,error=NULL,error_since=NULL,error_observed_at=NULL,next_attempt=NULL WHERE github_review_refresh.app_id = sqlc.arg(app_id) AND github_review_refresh.installation_id = sqlc.arg(installation_id) AND github_review_refresh.repository_id = sqlc.arg(repository_id) AND github_review_refresh.subject_kind = sqlc.arg(subject_kind) AND github_review_refresh.subject_key = sqlc.arg(subject_key);

-- name: WaitReviewRefresh :one
UPDATE github_review_refresh SET claim=NULL,claim_until=least(claim_until,clock_timestamp()),
api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_review_refresh.app_id = sqlc.arg(app_id) AND github_review_refresh.installation_id = sqlc.arg(installation_id) AND github_review_refresh.repository_id = sqlc.arg(repository_id) AND github_review_refresh.subject_kind = sqlc.arg(subject_kind) AND github_review_refresh.subject_key = sqlc.arg(subject_key) AND claim=sqlc.arg(holder)::uuid RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitReviewRefresh :one
UPDATE github_review_refresh SET api_wait_since=NULL WHERE github_review_refresh.app_id = sqlc.arg(app_id) AND github_review_refresh.installation_id = sqlc.arg(installation_id) AND github_review_refresh.repository_id = sqlc.arg(repository_id) AND github_review_refresh.subject_kind = sqlc.arg(subject_kind) AND github_review_refresh.subject_key = sqlc.arg(subject_key) AND claim=sqlc.arg(holder)::uuid
AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
AND (last_success_at IS NULL OR last_success_at<api_wait_since) RETURNING statement_timestamp()::timestamptz;

-- name: LoadCommentRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at, next_attempt,
    claim, claim_until, api_wait_since FROM github_comment_refresh WHERE github_comment_refresh.app_id = sqlc.arg(app_id) AND github_comment_refresh.installation_id = sqlc.arg(installation_id) AND github_comment_refresh.repository_id = sqlc.arg(repository_id) AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind) AND github_comment_refresh.subject_key = sqlc.arg(subject_key) AND github_comment_refresh.event = sqlc.arg(event)
AND (NOT sqlc.arg(require_parent)::boolean OR EXISTS (SELECT 1 FROM github_pull_request p WHERE p.repository_id=github_comment_refresh.repository_id AND p.number::text=github_comment_refresh.subject_key));

-- name: DeadlineCommentRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until ELSE sqlc.arg(fallback)::timestamptz END::timestamptz FROM github_comment_refresh WHERE github_comment_refresh.app_id = sqlc.arg(app_id) AND github_comment_refresh.installation_id = sqlc.arg(installation_id) AND github_comment_refresh.repository_id = sqlc.arg(repository_id) AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind) AND github_comment_refresh.subject_key = sqlc.arg(subject_key) AND github_comment_refresh.event = sqlc.arg(event) AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailCommentRefresh :exec
UPDATE github_comment_refresh SET error_kind=sqlc.arg(failure)::text,error=sqlc.arg(message)::text,
error_since=sqlc.arg(since)::timestamptz,error_observed_at=sqlc.arg(observed)::timestamptz,next_attempt=sqlc.arg(retry_at)::timestamptz WHERE github_comment_refresh.app_id = sqlc.arg(app_id) AND github_comment_refresh.installation_id = sqlc.arg(installation_id) AND github_comment_refresh.repository_id = sqlc.arg(repository_id) AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind) AND github_comment_refresh.subject_key = sqlc.arg(subject_key) AND github_comment_refresh.event = sqlc.arg(event);

-- name: SettleCommentRefresh :exec
UPDATE github_comment_refresh SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,error_kind=NULL,error=NULL,error_since=NULL,error_observed_at=NULL,next_attempt=NULL WHERE github_comment_refresh.app_id = sqlc.arg(app_id) AND github_comment_refresh.installation_id = sqlc.arg(installation_id) AND github_comment_refresh.repository_id = sqlc.arg(repository_id) AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind) AND github_comment_refresh.subject_key = sqlc.arg(subject_key) AND github_comment_refresh.event = sqlc.arg(event);

-- name: WaitCommentRefresh :one
UPDATE github_comment_refresh SET claim=NULL,claim_until=least(claim_until,clock_timestamp()),
api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_comment_refresh.app_id = sqlc.arg(app_id) AND github_comment_refresh.installation_id = sqlc.arg(installation_id) AND github_comment_refresh.repository_id = sqlc.arg(repository_id) AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind) AND github_comment_refresh.subject_key = sqlc.arg(subject_key) AND github_comment_refresh.event = sqlc.arg(event) AND claim=sqlc.arg(holder)::uuid RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitCommentRefresh :one
UPDATE github_comment_refresh SET api_wait_since=NULL WHERE github_comment_refresh.app_id = sqlc.arg(app_id) AND github_comment_refresh.installation_id = sqlc.arg(installation_id) AND github_comment_refresh.repository_id = sqlc.arg(repository_id) AND github_comment_refresh.subject_kind = sqlc.arg(subject_kind) AND github_comment_refresh.subject_key = sqlc.arg(subject_key) AND github_comment_refresh.event = sqlc.arg(event) AND claim=sqlc.arg(holder)::uuid
AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
AND (last_success_at IS NULL OR last_success_at<api_wait_since) RETURNING statement_timestamp()::timestamptz;

-- name: LoadCommitRefresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at, next_attempt,
    claim, claim_until, api_wait_since FROM github_commit_refresh WHERE github_commit_refresh.app_id = sqlc.arg(app_id) AND github_commit_refresh.installation_id = sqlc.arg(installation_id) AND github_commit_refresh.repository_id = sqlc.arg(repository_id) AND github_commit_refresh.subject_kind = sqlc.arg(subject_kind) AND github_commit_refresh.subject_key = sqlc.arg(subject_key) AND github_commit_refresh.event = sqlc.arg(event)
AND (NOT sqlc.arg(require_parent)::boolean OR EXISTS (SELECT 1 FROM github_pull_request p WHERE p.repository_id=github_commit_refresh.repository_id AND p.number::text=github_commit_refresh.subject_key AND p.head_sha != ''));

-- name: DeadlineCommitRefresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until ELSE sqlc.arg(fallback)::timestamptz END::timestamptz FROM github_commit_refresh WHERE github_commit_refresh.app_id = sqlc.arg(app_id) AND github_commit_refresh.installation_id = sqlc.arg(installation_id) AND github_commit_refresh.repository_id = sqlc.arg(repository_id) AND github_commit_refresh.subject_kind = sqlc.arg(subject_kind) AND github_commit_refresh.subject_key = sqlc.arg(subject_key) AND github_commit_refresh.event = sqlc.arg(event) AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: FailCommitRefresh :exec
UPDATE github_commit_refresh SET error_kind=sqlc.arg(failure)::text,error=sqlc.arg(message)::text,
error_since=sqlc.arg(since)::timestamptz,error_observed_at=sqlc.arg(observed)::timestamptz,next_attempt=sqlc.arg(retry_at)::timestamptz WHERE github_commit_refresh.app_id = sqlc.arg(app_id) AND github_commit_refresh.installation_id = sqlc.arg(installation_id) AND github_commit_refresh.repository_id = sqlc.arg(repository_id) AND github_commit_refresh.subject_kind = sqlc.arg(subject_kind) AND github_commit_refresh.subject_key = sqlc.arg(subject_key) AND github_commit_refresh.event = sqlc.arg(event);

-- name: SettleCommitRefresh :exec
UPDATE github_commit_refresh SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,error_kind=NULL,error=NULL,error_since=NULL,error_observed_at=NULL,next_attempt=NULL WHERE github_commit_refresh.app_id = sqlc.arg(app_id) AND github_commit_refresh.installation_id = sqlc.arg(installation_id) AND github_commit_refresh.repository_id = sqlc.arg(repository_id) AND github_commit_refresh.subject_kind = sqlc.arg(subject_kind) AND github_commit_refresh.subject_key = sqlc.arg(subject_key) AND github_commit_refresh.event = sqlc.arg(event);

-- name: WaitCommitRefresh :one
UPDATE github_commit_refresh SET claim=NULL,claim_until=least(claim_until,clock_timestamp()),
api_wait_since=CASE WHEN api_wait_since IS NULL OR api_wait_since<=last_success_at THEN clock_timestamp() ELSE api_wait_since END
WHERE github_commit_refresh.app_id = sqlc.arg(app_id) AND github_commit_refresh.installation_id = sqlc.arg(installation_id) AND github_commit_refresh.repository_id = sqlc.arg(repository_id) AND github_commit_refresh.subject_kind = sqlc.arg(subject_kind) AND github_commit_refresh.subject_key = sqlc.arg(subject_key) AND github_commit_refresh.event = sqlc.arg(event) AND claim=sqlc.arg(holder)::uuid RETURNING extract(epoch FROM clock_timestamp()-api_wait_since)::float8;

-- name: AdmitCommitRefresh :one
UPDATE github_commit_refresh SET api_wait_since=NULL WHERE github_commit_refresh.app_id = sqlc.arg(app_id) AND github_commit_refresh.installation_id = sqlc.arg(installation_id) AND github_commit_refresh.repository_id = sqlc.arg(repository_id) AND github_commit_refresh.subject_kind = sqlc.arg(subject_kind) AND github_commit_refresh.subject_key = sqlc.arg(subject_key) AND github_commit_refresh.event = sqlc.arg(event) AND claim=sqlc.arg(holder)::uuid
AND claim_until>clock_timestamp() AND api_wait_since=sqlc.arg(since)::timestamptz
AND (last_success_at IS NULL OR last_success_at<api_wait_since) RETURNING statement_timestamp()::timestamptz;

-- name: RefreshHealth :many
SELECT statement_timestamp()::timestamptz AS sampled_at, s.id, s.creation_proto, s.installation_id, s.repository_id, s.subject_key,
    a.valid_until, a.validated_installation_generation, i.generation,
    a.last_success_at AS grant_last_success_at, a.error AS grant_error, a.next_attempt AS grant_next_attempt, a.claim_until AS grant_claim_until,
    p.last_success_at AS pr_last_success_at, p.error AS pr_error, p.next_attempt AS pr_next_attempt, p.claim_until AS pr_claim_until,
    c.last_success_at AS checks_last_success_at, c.error AS checks_error, c.next_attempt AS checks_next_attempt, c.claim_until AS checks_claim_until,
    t.last_success_at AS statuses_last_success_at, t.error AS statuses_error, t.next_attempt AS statuses_next_attempt, t.claim_until AS statuses_claim_until,
    r.last_success_at AS reviews_last_success_at, r.error AS reviews_error, r.next_attempt AS reviews_next_attempt, r.claim_until AS reviews_claim_until,
    m.last_success_at AS conversation_last_success_at, m.error AS conversation_error, m.next_attempt AS conversation_next_attempt, m.claim_until AS conversation_claim_until,
    l.last_success_at AS inline_last_success_at, l.error AS inline_error, l.next_attempt AS inline_next_attempt, l.claim_until AS inline_claim_until
FROM (
    SELECT id, creation_proto, github_app_id AS app_id, github_installation_id AS installation_id,
        github_repository_id AS repository_id, github_subject_kind AS subject_kind, github_subject_key AS subject_key
    FROM subscription
    WHERE source_provider = 'github' AND github_subject_kind = 'pull_request' AND github_app_id = $1::bigint
        AND expires_at > statement_timestamp()
) s
JOIN github_installation i USING (app_id, installation_id)
LEFT JOIN github_repository_access a USING (app_id, installation_id, repository_id)
LEFT JOIN (SELECT * FROM github_commit_refresh WHERE event = 'check_run') c
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN (SELECT * FROM github_commit_refresh WHERE event = 'status') t
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN github_review_refresh r USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN (SELECT * FROM github_comment_refresh WHERE event = 'issue_comment') m
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN (SELECT * FROM github_comment_refresh WHERE event = 'pull_request_review_comment') l
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN github_subject p ON p.repository_id = s.repository_id AND p.kind = s.subject_kind AND p.subject_key = s.subject_key;
