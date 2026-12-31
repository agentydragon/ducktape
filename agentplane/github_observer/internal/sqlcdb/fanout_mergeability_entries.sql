-- name: MergeabilityHead :one
SELECT p.snapshot_version, p.state, p.mergeability,
        p.base_ref, p.head_sha, p.base_sha, p.observed_at, r.full_name
        FROM github_pull_request p JOIN github_repository r USING (repository_id)
        WHERE p.repository_id = $1 AND p.number = $2;

-- name: MergeabilityEvents :many
SELECT sequence, payload_json, payload_proto FROM github_mergeability_event WHERE github_mergeability_event.app_id = $1 AND github_mergeability_event.installation_id = $2 AND github_mergeability_event.repository_id = $3 AND github_mergeability_event.pull_request_number = $4
            AND sequence > $5 ORDER BY sequence LIMIT $6;

-- name: AdvanceMergeability :exec
UPDATE subscription SET github_mergeability_after_sequence = $2,
            github_mergeability_initialized = $3 WHERE id = $1;
