-- name: LockWatch :exec
SELECT pg_advisory_xact_lock(hashtextextended($1, 0));

-- name: InsertWatch :exec
INSERT INTO subscription (id, creation_proto, source_provider, actions_after_sequence,
    github_start_position, github_app_id, github_installation_id, github_repository_id, github_subject_kind,
    github_subject_key, github_commit_after_sequence, github_pr_state_after_sequence,
    github_mergeability_after_sequence, generation, expires_at, next_attempt, due_reason, due_reason_at,
    owner_identity_name, owner_identity_uid)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, 0, $14, $15, 'follow', $15, $16, $17);
