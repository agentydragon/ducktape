-- name: LockReceipt :exec
SELECT pg_advisory_xact_lock($1);

-- name: HasAsync :one
SELECT EXISTS (SELECT 1 FROM github_delivery_work);

-- name: Receive :one
WITH prior AS (
    SELECT position, received_at, digest FROM github_delivery WHERE github_delivery.app_id = $1 AND github_delivery.delivery_id = $2
), inserted AS (
    INSERT INTO github_delivery (app_id, delivery_id, installation_id, repository_id, event, action, digest, raw_body, fact_json)
    SELECT $1, $2, $3, $4, $5, $6, $7, $8::bytea, $9::json
    WHERE NOT EXISTS (SELECT FROM prior)
    RETURNING position, received_at
), queued AS (
    INSERT INTO github_delivery_work (delivery_position, projection)
    SELECT position, sqlc.narg(projection)::text::json
    FROM inserted WHERE sqlc.narg(projection)::text IS NOT NULL
)
SELECT position, received_at, digest FROM prior
UNION ALL
SELECT position, received_at, NULL FROM inserted;

-- name: HasPending :one
SELECT EXISTS (SELECT 1 FROM github_delivery_work);

-- name: NextDelivery :one
SELECT w.delivery_position, w.projection, d.app_id, d.installation_id, d.event, d.action, d.received_at,
    CASE WHEN d.event IN ('issue_comment', 'pull_request_review_comment') THEN convert_to(d.fact_json::text,'UTF8') END::bytea AS comment_fact
FROM (SELECT * FROM github_delivery_work ORDER BY delivery_position LIMIT 1) w
JOIN github_delivery d ON d.position = w.delivery_position;

-- name: DeleteWork :exec
DELETE FROM github_delivery_work WHERE delivery_position = $1;

-- name: InsertDeliverySubjectKey :exec
INSERT INTO github_subject (repository_id, kind, subject_key, generation) VALUES ($1, $2, $3, 0)
ON CONFLICT DO NOTHING;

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
