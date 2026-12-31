-- name: EnsureReviewRefresh :exec
INSERT INTO github_review_refresh
        (app_id, installation_id, repository_id, subject_kind, subject_key, generation)
        VALUES ($1, $2, $3, 'pull_request', $4, 0) ON CONFLICT DO NOTHING;

-- name: ReviewParent :one
SELECT s.generation, (p.repository_id IS NOT NULL)::boolean AS present
        FROM github_subject s LEFT JOIN github_pull_request p ON p.repository_id = s.repository_id
            AND p.number::text = s.subject_key
        WHERE s.repository_id = $1 AND s.kind = 'pull_request' AND s.subject_key = $2;

-- name: InvalidateReview :exec
UPDATE github_review_refresh SET generation = generation + 1, last_success_at = NULL,
        next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
        WHERE repository_id = $1 AND subject_kind = 'pull_request' AND subject_key = $2;

-- name: InvalidateOtherReviews :exec
UPDATE github_review_refresh SET generation = generation + 1, last_success_at = NULL,
        next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
        WHERE repository_id = $3 AND subject_kind = 'pull_request' AND subject_key = $4
            AND NOT (app_id = $1 AND installation_id = $2);

-- name: CurrentPR :one
SELECT pr_state, poll_through_position,
                pr_state = $7 AND head_sha = $8 AND base_ref = $9 AS same_state, COALESCE(action, '')
            FROM github_pr_state_current WHERE github_pr_state_current.app_id = $1 AND github_pr_state_current.installation_id = $2 AND github_pr_state_current.repository_id = $3
                AND github_pr_state_current.pull_request_number = $4 AND github_pr_state_current.event = $5 AND entity_id = $6;

-- name: CurrentReview :one
SELECT review_state, poll_through_position,
                reviewer_id = $7 AND review_state = $8 AND commit_sha = $9 AS same_state, COALESCE(action, '')
            FROM github_pr_state_current WHERE github_pr_state_current.app_id = $1 AND github_pr_state_current.installation_id = $2 AND github_pr_state_current.repository_id = $3
                AND github_pr_state_current.pull_request_number = $4 AND github_pr_state_current.event = $5 AND entity_id = $6;

-- name: InsertPREvent :one
INSERT INTO github_pr_state_event
            (app_id, installation_id, repository_id, pull_request_number, event, payload_json, payload_proto, action)
            VALUES ($1, $2, $3, $4, $5, sqlc.arg(payload)::json, sqlc.arg(payload_proto)::bytea, sqlc.narg(action)) RETURNING sequence;

-- name: UpsertPRState :one
INSERT INTO github_pr_state_current
        (app_id, installation_id, repository_id, pull_request_number, event, entity_id, last_sequence, payload_json, payload_proto, action, pr_state, head_sha, base_ref, reviewer_id, review_state, commit_sha)
        VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.arg(payload)::json, sqlc.arg(payload_proto)::bytea, sqlc.narg(action), sqlc.narg(pr_state), sqlc.narg(head_sha), sqlc.narg(base_ref), sqlc.narg(reviewer_id), sqlc.narg(review_state), sqlc.narg(commit_sha))
        ON CONFLICT (app_id, installation_id, repository_id, pull_request_number, event, entity_id)
        DO UPDATE SET last_sequence = EXCLUDED.last_sequence, payload_json = EXCLUDED.payload_json, payload_proto = EXCLUDED.payload_proto,
            action = EXCLUDED.action, pr_state = EXCLUDED.pr_state, head_sha = EXCLUDED.head_sha, base_ref = EXCLUDED.base_ref, reviewer_id = EXCLUDED.reviewer_id, review_state = EXCLUDED.review_state, commit_sha = EXCLUDED.commit_sha
        RETURNING COALESCE(action, '');

-- name: WakeSubject :exec
UPDATE github_subject SET generation = generation + 1
        WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key = $2;
