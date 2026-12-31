-- name: ReadPending :one
SELECT creation_proto, source_provider,
        github_mergeability_after_sequence, github_mergeability_initialized,
        github_commit_after_sequence, github_pr_state_after_sequence, github_comments_since
        FROM subscription WHERE id = $1;

-- name: RecordObserved :exec
INSERT INTO github_subscription_observation (subscription_id, event, sequence)
        VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: ReadCommitSnapshots :many
SELECT e.app_id,e.repository_id,e.event,e.sequence,e.payload_json AS body, e.payload_proto FROM github_commit_subscription_snapshot e
 WHERE e.app_id=sqlc.arg(app_id) AND e.installation_id=sqlc.arg(installation_id) AND e.repository_id=sqlc.arg(repository_id)
 AND e.subscription_id=sqlc.arg(subscription_id) ORDER BY e.sequence LIMIT sqlc.arg(page_size)::int;

-- name: DeleteCommitSnapshot :exec
DELETE FROM github_commit_subscription_snapshot WHERE subscription_id=$1 AND sequence=$2;

-- name: ReadCommitTransitions :many
SELECT e.app_id,e.repository_id,e.event,e.sequence,e.payload_json AS body, e.payload_proto FROM github_commit_event e
 WHERE e.app_id=sqlc.arg(app_id) AND e.installation_id=sqlc.arg(installation_id) AND e.repository_id=sqlc.arg(repository_id)
 AND ((sqlc.arg(check_runs)::boolean AND e.event='check_run' AND (NOT sqlc.arg(completed_only)::boolean OR e.check_status='completed'))
 OR (sqlc.arg(statuses)::boolean AND e.event='status')) AND EXISTS (SELECT 1 FROM github_subject_revision r WHERE r.repository_id=e.repository_id AND r.kind=sqlc.arg(kind) AND r.subject_key=sqlc.arg(subject_key) AND r.sha=e.head_sha) AND e.sequence>sqlc.arg(after_sequence)
 AND NOT EXISTS (SELECT 1 FROM github_subscription_observation given WHERE given.subscription_id=sqlc.arg(subscription_id)
 AND given.event=e.event AND given.sequence=e.sequence) ORDER BY e.sequence LIMIT sqlc.arg(page_size)::int;

-- name: ReadPRSnapshots :many
SELECT e.app_id,e.repository_id,e.event,e.sequence,e.payload_json AS body, e.payload_proto FROM github_pr_state_subscription_snapshot e
 WHERE e.app_id=sqlc.arg(app_id) AND e.installation_id=sqlc.arg(installation_id) AND e.repository_id=sqlc.arg(repository_id)
 AND e.subscription_id=sqlc.arg(subscription_id) ORDER BY e.sequence LIMIT sqlc.arg(page_size)::int;

-- name: DeletePRSnapshot :exec
DELETE FROM github_pr_state_subscription_snapshot WHERE subscription_id=$1 AND sequence=$2;

-- name: ReadPRTransitions :many
SELECT e.app_id,e.repository_id,e.event,e.sequence,e.payload_json AS body, e.payload_proto FROM github_pr_state_event e
 WHERE e.app_id=sqlc.arg(app_id) AND e.installation_id=sqlc.arg(installation_id) AND e.repository_id=sqlc.arg(repository_id)
 AND (e.event=ANY(sqlc.arg(events)::text[]) OR (e.event,e.action) IN
 (SELECT unnest(sqlc.arg(action_events)::text[]),unnest(sqlc.arg(actions)::text[]))) AND e.pull_request_number=sqlc.arg(pr_number) AND e.sequence>sqlc.arg(after_sequence)
 AND NOT EXISTS (SELECT 1 FROM github_subscription_observation given WHERE given.subscription_id=sqlc.arg(subscription_id)
 AND given.event=e.event AND given.sequence=e.sequence) ORDER BY e.sequence LIMIT sqlc.arg(page_size)::int;

-- name: ReadCommentTransitions :many
SELECT e.app_id,e.repository_id,e.event,e.sequence,e.payload::json AS body, e.payload_proto FROM github_comment_event e
 WHERE e.app_id=sqlc.arg(app_id) AND e.installation_id=sqlc.arg(installation_id) AND e.repository_id=sqlc.arg(repository_id)
 AND e.pull_request_number=sqlc.arg(pr_number) AND e.event=ANY(sqlc.arg(names)::text[]) AND e.payload IS NOT NULL AND least(e.updated_at,e.created_at)>=sqlc.arg(since)::timestamptz
 AND NOT EXISTS (SELECT 1 FROM github_subscription_observation given WHERE given.subscription_id=sqlc.arg(subscription_id)
 AND given.event=e.event AND given.sequence=e.sequence) ORDER BY e.sequence LIMIT sqlc.arg(page_size)::int;
