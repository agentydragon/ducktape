-- name: AdvisoryLock :exec
SELECT pg_advisory_xact_lock($1);

-- name: Receive :one
-- The receipt lock serializes this statement with cleanup. A digest conflict
-- rolls the transaction back, including any renewal.
WITH cutoff AS (
    SELECT statement_timestamp() - make_interval(secs => sqlc.arg(window_seconds)::float8) AS oldest
), forgotten AS (
    DELETE FROM github_expired_delivery e WHERE e.app_id = $1 AND e.delivery_id = $2
    AND e.last_arrival_at < (SELECT oldest FROM cutoff)
), expired AS (
    UPDATE github_expired_delivery e SET last_arrival_at = statement_timestamp()
    WHERE e.app_id = $1 AND e.delivery_id = $2 AND e.last_arrival_at >= (SELECT oldest FROM cutoff)
    RETURNING digest
), live AS (
    UPDATE github_delivery d SET last_arrival_at = statement_timestamp()
    WHERE d.app_id = $1 AND d.delivery_id = $2 AND NOT EXISTS (SELECT FROM expired)
    RETURNING digest
), prior AS (
    SELECT digest FROM expired UNION ALL SELECT digest FROM live
), inserted AS (
    INSERT INTO github_delivery (app_id, delivery_id, installation_id, repository_id, event, action, digest, raw_body, fact_proto, push_ref, push_after, provider_updated_at)
    SELECT $1, $2, $3, $4, $5, $6, $7, sqlc.arg(raw_payload)::bytea,
        sqlc.arg(fact_proto)::bytea, sqlc.narg(push_ref)::text, sqlc.narg(push_after)::text, sqlc.narg(provider_updated_at)::timestamptz
    WHERE NOT EXISTS (SELECT FROM prior)
    RETURNING position
), queued AS (
    INSERT INTO github_delivery_work (delivery_position, projection_proto)
    SELECT position, sqlc.arg(projection_proto)::bytea FROM inserted
)
SELECT digest FROM prior
UNION ALL
SELECT NULL::bytea AS digest FROM inserted;

-- name: HasPending :one
SELECT EXISTS (SELECT 1 FROM github_delivery_work);

-- name: NextDelivery :one
SELECT w.delivery_position, w.projection_proto, d.app_id, d.installation_id, d.event, d.action, d.received_at,
    CASE WHEN d.event IN ('issue_comment', 'pull_request_review_comment') THEN d.fact_proto END::bytea AS comment_proto
FROM (SELECT * FROM github_delivery_work ORDER BY delivery_position LIMIT 1) w
JOIN github_delivery d ON d.position = w.delivery_position;

-- name: DeleteWork :exec
DELETE FROM github_delivery_work WHERE delivery_position = $1;

-- name: SetHead :exec
UPDATE github_delivery SET head_sha = $2, commit_normalized = $3, pr_normalized = $4, pr_normalized_action = $5,
    comment_covered_through = $6
WHERE position = $1;

-- name: InsertDeliverySubject :exec
INSERT INTO github_delivery_subject (delivery_position, repository_id, kind, subject_key) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: InsertInstallation :exec
INSERT INTO github_installation (app_id, installation_id, generation) VALUES ($1, $2, 1)
        ON CONFLICT (app_id, installation_id) DO UPDATE SET generation = github_installation.generation + 1;

-- name: InvalidateSubjects :exec
UPDATE github_subject SET generation = generation + 1, last_success_at = NULL, claim = NULL, claim_until = NULL
WHERE repository_id IN (
    SELECT repository_id FROM github_repository_access WHERE github_repository_access.app_id = $1 AND github_repository_access.installation_id = $2);

-- name: InvalidateAccess :exec
UPDATE github_repository_access
SET generation = generation + 1, valid_until = NULL, claim = NULL, claim_until = NULL
WHERE app_id = $1 AND installation_id = $2;

-- name: InvalidateComments :exec
UPDATE github_comment_refresh SET generation = generation + 1,
        next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt ELSE now() END,
        claim = NULL, claim_until = NULL WHERE app_id = $1 AND installation_id = $2;

-- name: InvalidateCommitGrants :exec
UPDATE github_commit_refresh SET generation = generation + 1, last_success_at = NULL,
            next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
            WHERE app_id = $1 AND installation_id = $2;

-- name: InvalidateReviewGrants :exec
UPDATE github_review_refresh SET generation = generation + 1, last_success_at = NULL,
            next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
            WHERE app_id = $1 AND installation_id = $2;
