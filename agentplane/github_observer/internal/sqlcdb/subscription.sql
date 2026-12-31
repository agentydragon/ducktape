-- name: SubscriptionHead :one
SELECT
        (SELECT coalesce(max(position), 0)::bigint FROM github_delivery) AS delivery,
        (SELECT coalesce(max(sequence), 0)::bigint FROM github_commit_event) AS commits,
        (SELECT coalesce(max(sequence), 0)::bigint FROM github_pr_state_event) AS states,
        (SELECT coalesce(max(sequence), 0)::bigint FROM github_mergeability_event) AS merges;

-- name: InsertSubject :exec
INSERT INTO github_subject (repository_id, kind, subject_key, generation) VALUES ($1, $2, $3, 0) ON CONFLICT DO NOTHING;

-- name: SnapshotCommit :exec
INSERT INTO github_commit_subscription_snapshot
        (subscription_id, app_id, installation_id, repository_id, event, sequence, payload_json, payload_proto)
        SELECT sqlc.arg(subscription_id), c.app_id, c.installation_id, c.repository_id, c.event, c.last_sequence, c.payload_json, c.payload_proto
        FROM (
            SELECT c.*, row_number() OVER (
                PARTITION BY c.installation_id, c.repository_id, c.event,
                    CASE WHEN c.event = 'check_run' THEN c.check_app_id END,
                    CASE WHEN c.event = 'check_run' THEN c.check_name_bytes END,
                    CASE WHEN c.event = 'status' OR c.check_app_id IS NULL
                        THEN c.entity_key END
                ORDER BY c.provider_id DESC
            ) AS attempt
            FROM github_commit_current c
            JOIN github_pull_request p ON p.repository_id = sqlc.arg(repository_id) AND p.number::text = sqlc.arg(subject_key)::text AND p.head_sha = c.head_sha

        JOIN github_repository_access a ON a.app_id = c.app_id AND a.installation_id = c.installation_id
            AND a.repository_id = c.repository_id AND a.valid_until > now() AND a.error IS NULL
        JOIN github_installation i ON i.app_id = a.app_id AND i.installation_id = a.installation_id
            AND i.generation = a.validated_installation_generation
            WHERE c.app_id = sqlc.arg(app_id) AND c.repository_id = sqlc.arg(repository_id) AND c.installation_id = sqlc.arg(installation_id)
        ) c
        -- Apply the completed filter after choosing the newest attempt, so a rerun hides its old result.
        WHERE c.attempt = 1 AND ((sqlc.arg(check_runs)::boolean AND c.event='check_run' AND (NOT sqlc.arg(completed_only)::boolean OR c.check_status='completed'))
 OR (sqlc.arg(statuses)::boolean AND c.event='status'))
        ON CONFLICT DO NOTHING;

-- name: SnapshotPR :exec
INSERT INTO github_pr_state_subscription_snapshot
        (subscription_id, app_id, installation_id, repository_id, pull_request_number, event, sequence, payload_json, payload_proto)
        SELECT sqlc.arg(subscription_id), c.app_id, c.installation_id, c.repository_id, c.pull_request_number, c.event, c.last_sequence, c.payload_json, c.payload_proto
        FROM github_pr_state_current c

        JOIN github_repository_access a ON a.app_id = c.app_id AND a.installation_id = c.installation_id
            AND a.repository_id = c.repository_id AND a.valid_until > now() AND a.error IS NULL
        JOIN github_installation i ON i.app_id = a.app_id AND i.installation_id = a.installation_id
            AND i.generation = a.validated_installation_generation
        WHERE c.app_id = sqlc.arg(app_id) AND c.installation_id = sqlc.arg(installation_id) AND c.repository_id = sqlc.arg(repository_id) AND c.pull_request_number = sqlc.arg(pr_number)
            AND c.last_sequence > 0 AND (c.event=ANY(sqlc.arg(events)::text[]) OR (c.event,c.action) IN
 (SELECT unnest(sqlc.arg(action_events)::text[]),unnest(sqlc.arg(actions)::text[])))
        ON CONFLICT DO NOTHING;
