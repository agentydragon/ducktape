-- name: EnsureCommitRefresh :exec
INSERT INTO github_commit_refresh
        (app_id, installation_id, repository_id, subject_kind, subject_key, event, generation)
        VALUES ($1, $2, $3, 'pull_request', $4, $5, 0) ON CONFLICT DO NOTHING;

-- name: CommitParent :one
SELECT s.generation, p.head_sha
        FROM github_subject s LEFT JOIN github_pull_request p ON p.repository_id = s.repository_id
            AND p.number::text = s.subject_key
        WHERE s.repository_id = $1 AND s.kind = $2 AND s.subject_key = $3;

-- name: InvalidateCommit :exec
UPDATE github_commit_refresh c
        SET generation = generation + 1, claim = NULL, claim_until = NULL
        WHERE c.app_id = $1 AND c.repository_id = $2 AND c.event = $4 AND c.claim IS NOT NULL AND EXISTS (
            SELECT 1 FROM github_pull_request p
            WHERE p.repository_id = c.repository_id AND p.number::text = c.subject_key AND p.head_sha = $3);

-- name: AppendCheckRun :execrows
WITH appended AS (
        INSERT INTO github_commit_event (app_id, installation_id, repository_id, head_sha, event, payload_json, payload_proto, check_status)
        SELECT sqlc.arg(app_id), sqlc.arg(installation_id), sqlc.arg(repository_id), sqlc.arg(sha)::varchar, sqlc.arg(event)::varchar, sqlc.arg(payload)::json, sqlc.arg(payload_proto)::bytea, sqlc.arg(check_status)::text
        WHERE NOT EXISTS (
            SELECT 1 FROM github_commit_current
            WHERE app_id = sqlc.arg(app_id) AND installation_id = sqlc.arg(installation_id) AND repository_id = sqlc.arg(repository_id) AND head_sha = sqlc.arg(sha)::varchar
                AND event = sqlc.arg(event)::varchar AND entity_key = sqlc.arg(entity_key)::varchar AND ((sqlc.arg(position)::bigint > 0 AND github_commit_current.poll_through_position >= sqlc.arg(position)) OR (github_commit_current.provider_id = sqlc.arg(provider)
            AND github_commit_current.check_app_id IS NOT DISTINCT FROM sqlc.narg(check_app_id)
            AND github_commit_current.check_name_bytes IS NOT DISTINCT FROM sqlc.arg(check_name)::bytea
            AND github_commit_current.check_status IS NOT DISTINCT FROM sqlc.arg(check_status)
            AND github_commit_current.check_conclusion IS NOT DISTINCT FROM sqlc.narg(conclusion)))
        )
        RETURNING app_id, installation_id, repository_id, head_sha, event, sequence, payload_json, payload_proto
    )
    INSERT INTO github_commit_current
        (app_id, installation_id, repository_id, head_sha, event, entity_key, last_sequence, payload_json, payload_proto, check_name_bytes, provider_id, observed_at, check_app_id, check_status, check_conclusion)
        SELECT app_id, installation_id, repository_id, head_sha, event, sqlc.arg(entity_key)::varchar, sequence, payload_json, payload_proto, sqlc.arg(check_name)::bytea,
            sqlc.arg(provider)::bigint, sqlc.arg(observed_at)::timestamptz, sqlc.narg(check_app_id)::bigint, sqlc.arg(check_status)::text, sqlc.narg(conclusion)::text FROM appended
        ON CONFLICT (app_id, installation_id, repository_id, head_sha, event, entity_key) DO UPDATE SET
            last_sequence = EXCLUDED.last_sequence,
            payload_json = EXCLUDED.payload_json, check_name_bytes = EXCLUDED.check_name_bytes,
            payload_proto = EXCLUDED.payload_proto, provider_id = EXCLUDED.provider_id, observed_at = EXCLUDED.observed_at, check_app_id = EXCLUDED.check_app_id, check_status = EXCLUDED.check_status, check_conclusion = EXCLUDED.check_conclusion;

-- name: AppendCommitStatus :execrows
WITH appended AS (
        INSERT INTO github_commit_event (app_id, installation_id, repository_id, head_sha, event, payload_json, payload_proto)
        SELECT sqlc.arg(app_id), sqlc.arg(installation_id), sqlc.arg(repository_id), sqlc.arg(sha)::varchar, sqlc.arg(event)::varchar, sqlc.arg(payload)::json, sqlc.arg(payload_proto)::bytea
        WHERE NOT EXISTS (
            SELECT 1 FROM github_commit_current
            WHERE app_id = sqlc.arg(app_id) AND installation_id = sqlc.arg(installation_id) AND repository_id = sqlc.arg(repository_id) AND head_sha = sqlc.arg(sha)::varchar
                AND event = sqlc.arg(event)::varchar AND entity_key = sqlc.arg(entity_key)::varchar AND github_commit_current.provider_id >= sqlc.arg(provider)
        )
        RETURNING app_id, installation_id, repository_id, head_sha, event, sequence, payload_json, payload_proto
    )
    INSERT INTO github_commit_current
        (app_id, installation_id, repository_id, head_sha, event, entity_key, last_sequence, payload_json, payload_proto, check_name_bytes, provider_id, observed_at, commit_state)
        SELECT app_id, installation_id, repository_id, head_sha, event, sqlc.arg(entity_key)::varchar, sequence, payload_json, payload_proto, NULL::bytea,
            sqlc.arg(provider)::bigint, sqlc.arg(observed_at)::timestamptz, sqlc.arg(commit_state)::text FROM appended
        ON CONFLICT (app_id, installation_id, repository_id, head_sha, event, entity_key) DO UPDATE SET
            last_sequence = EXCLUDED.last_sequence,
            payload_json = EXCLUDED.payload_json, check_name_bytes = EXCLUDED.check_name_bytes,
            payload_proto = EXCLUDED.payload_proto, provider_id = EXCLUDED.provider_id, observed_at = EXCLUDED.observed_at, commit_state = EXCLUDED.commit_state;

-- name: InvalidatePRCommits :exec
UPDATE github_commit_refresh SET generation = generation + 1, last_success_at = NULL,
        next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
        WHERE repository_id = $1 AND subject_kind = 'pull_request' AND subject_key = $2 AND (sqlc.arg(all_apps)::boolean OR app_id=sqlc.arg(app_id));
