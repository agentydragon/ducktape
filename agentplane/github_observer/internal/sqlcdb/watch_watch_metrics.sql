-- name: WatchCounts :many
SELECT s.source_provider, coalesce(s.github_subject_kind, ''),
    CASE WHEN s.github_subject_kind = 'pull_request' THEN coalesce(lower(p.state::text), 'unknown') ELSE '' END AS pr_state,
    s.expires_at > now() AS live, count(*)
FROM subscription s
LEFT JOIN github_pull_request p ON s.github_subject_kind = 'pull_request'
    AND p.repository_id = s.github_repository_id AND p.number::text = s.github_subject_key
GROUP BY 1, 2, 3, 4;
