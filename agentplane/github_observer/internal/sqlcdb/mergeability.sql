-- name: PreviousHead :one
SELECT head_sha FROM github_pull_request WHERE github_pull_request.repository_id = $1 AND number = $2;

-- name: PreviousPR :one
SELECT pr_state, head_sha, base_ref
        FROM github_pr_state_current WHERE github_pr_state_current.app_id = $1 AND github_pr_state_current.installation_id = $2 AND github_pr_state_current.repository_id = $3
            AND github_pr_state_current.pull_request_number = $4 AND github_pr_state_current.event = 'pull_request' AND entity_id = $4;

-- name: SettledMergeability :one
SELECT last_settled_mergeability, base_ref, base_sha, head_sha, state, mergeability_pending_since,
        CASE WHEN (base_ref, head_sha, state, mergeability) = (sqlc.arg(base_ref), sqlc.arg(head_sha), sqlc.arg(state), sqlc.arg(mergeability))
            THEN mergeability_recheck_attempt ELSE 0 END AS attempt,
        CASE WHEN (base_ref, head_sha, state) = (sqlc.arg(base_ref), sqlc.arg(head_sha), sqlc.arg(state)) THEN mergeability_head_rechecks ELSE 0 END AS head_rechecks
        FROM github_pull_request WHERE github_pull_request.repository_id = $1 AND number = $2;

-- name: UpsertPR :exec
INSERT INTO github_pull_request AS p (repository_id, number, base_ref, head_sha, base_sha, state, mergeability, last_settled_mergeability, observed_at, merge_commit_sha, mergeability_recheck_attempt, mergeability_head_rechecks)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (repository_id, number) DO UPDATE SET base_ref = EXCLUDED.base_ref,
    head_sha = EXCLUDED.head_sha, base_sha = EXCLUDED.base_sha, state = EXCLUDED.state,
    mergeability = EXCLUDED.mergeability, last_settled_mergeability = EXCLUDED.last_settled_mergeability,
    observed_at = EXCLUDED.observed_at, merge_commit_sha = EXCLUDED.merge_commit_sha,
    mergeability_recheck_attempt = EXCLUDED.mergeability_recheck_attempt,
    mergeability_head_rechecks = EXCLUDED.mergeability_head_rechecks,
    snapshot_version = p.snapshot_version + CASE WHEN
        (p.base_ref, p.head_sha, p.base_sha, p.state, p.mergeability) IS DISTINCT FROM
        (EXCLUDED.base_ref, EXCLUDED.head_sha, EXCLUDED.base_sha, EXCLUDED.state, EXCLUDED.mergeability)
        THEN 1 ELSE 0 END;

-- name: ScheduleSubject :exec
UPDATE github_subject SET next_attempt = $4
            WHERE repository_id = $1 AND kind = $2 AND subject_key = $3;

-- name: InsertMergeabilityEvent :exec
INSERT INTO github_mergeability_event
        (app_id, installation_id, repository_id, pull_request_number, payload_json, payload_proto) VALUES ($1, $2, $3, $4, sqlc.arg(payload)::json, sqlc.arg(payload_proto)::bytea);

-- name: InvalidateSubject :execrows
UPDATE github_subject
                SET generation = generation + 1, last_success_at = NULL,
                    next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
                WHERE repository_id = $1 AND kind = $2 AND subject_key = $3;

-- name: ChangedHead :one
SELECT head_sha FROM github_pull_request WHERE github_pull_request.repository_id = $1 AND number::text = $2::text;

-- name: InvalidateRevision :exec
UPDATE github_subject SET generation = generation + 1, last_success_at = NULL,
                next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
                WHERE repository_id = $1 AND kind = 'branch' AND subject_key = $2;

-- name: InvalidateBase :execrows
WITH affected AS (
                SELECT s.subject_key FROM github_subject s
                LEFT JOIN github_pull_request p ON p.repository_id = s.repository_id AND p.number::text = s.subject_key
                WHERE s.repository_id = $1 AND s.kind = 'pull_request'
                    AND (s.claim IS NOT NULL OR s.last_success_at IS NOT NULL OR (s.next_attempt IS NOT NULL AND s.error IS NULL))
                    AND (s.claim IS NOT NULL OR p.number IS NULL OR (p.state = 'OPEN' AND p.base_ref = $2))
            )
            UPDATE github_subject s
                SET generation = generation + 1, last_success_at = NULL,
                    next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
                FROM affected WHERE s.repository_id = $1 AND s.kind = 'pull_request' AND s.subject_key = affected.subject_key;
