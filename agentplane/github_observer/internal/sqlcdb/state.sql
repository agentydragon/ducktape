-- name: AddRevision :execrows
INSERT INTO github_subject_revision (repository_id, kind, subject_key, sha)
VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: LastDelivery :one
SELECT coalesce(max(delivery_position), 0)::bigint FROM github_delivery_work;

-- name: RefreshHealth :many
SELECT statement_timestamp()::timestamptz AS sampled_at, s.id, s.creation_proto, s.installation_id, s.repository_id, s.subject_key,
    pr.mergeability_pending_since, a.valid_until, a.validated_installation_generation, i.generation,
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
LEFT JOIN github_pull_request pr ON pr.repository_id = s.repository_id AND pr.number::text = s.subject_key
LEFT JOIN github_subject p ON p.repository_id = s.repository_id AND p.kind = s.subject_kind AND p.subject_key = s.subject_key;
