-- name: Publish :one
WITH direct AS (
    SELECT (item->>'RepositoryID')::bigint AS "RepositoryID", (item->>'Kind') AS "Kind", (item->>'Key') AS "Key" FROM jsonb_array_elements(nullif(sqlc.arg(changes)::jsonb->'subjects','null'::jsonb)) AS items(item)
), revisions AS (
    SELECT (item->>'RepositoryID')::bigint AS "RepositoryID", (item->>'SHA') AS "SHA" FROM jsonb_array_elements(nullif(sqlc.arg(changes)::jsonb->'revisions','null'::jsonb)) AS items(item)
), bases AS (
    SELECT (item->>'RepositoryID')::bigint AS "RepositoryID", (item->>'Key') AS "Key" FROM jsonb_array_elements(nullif(sqlc.arg(changes)::jsonb->'bases','null'::jsonb)) AS items(item)
), candidates AS MATERIALIZED (
    SELECT s.id, link.named FROM subscription s
    CROSS JOIN LATERAL (SELECT EXISTS (
        SELECT 1 FROM direct d WHERE (d."RepositoryID", d."Kind", d."Key") =
            (s.github_repository_id, s.github_subject_kind, s.github_subject_key)) AS named) link
    WHERE s.github_app_id = $1 AND s.expires_at > now()
        AND (sqlc.arg(wake_all) OR link.named
        OR EXISTS (
            SELECT 1 FROM revisions h
            JOIN github_subject_revision r ON r.repository_id = h."RepositoryID" AND r.sha = h."SHA"
            WHERE (r.repository_id, r.kind, r.subject_key) =
                (s.github_repository_id, s.github_subject_kind, s.github_subject_key))
        OR (s.github_subject_kind = 'pull_request' AND EXISTS (
            SELECT 1 FROM bases b
            JOIN github_subject subject ON subject.repository_id = b."RepositoryID"
                AND subject.kind = 'pull_request' AND subject.subject_key = s.github_subject_key
            LEFT JOIN github_pull_request p ON p.repository_id = subject.repository_id AND p.number::text = subject.subject_key
            WHERE b."RepositoryID" = s.github_repository_id AND (subject.claim IS NOT NULL
                OR subject.last_success_at IS NULL OR p.number IS NULL OR (p.state = 'OPEN' AND p.base_ref = b."Key")))))
), locked AS MATERIALIZED (
    SELECT s.id, s.next_attempt, s.error, s.claim IS NOT NULL AS claimed,
        s.github_shadow_candidate,
        CASE WHEN sqlc.arg(mode) = 'targeted' THEN
            sqlc.arg(wake_all) OR sqlc.arg(ci_event)::text = '' OR s.github_ci_events IS NULL OR sqlc.arg(ci_event) = ANY(s.github_ci_events)
            OR (c.named AND cardinality(s.github_ci_events) > 0)
        ELSE c.id IS NOT NULL END AS candidate
    FROM subscription s LEFT JOIN candidates c ON c.id = s.id
    WHERE s.github_app_id = $1 AND s.expires_at > now()
        AND (sqlc.arg(mode) <> 'targeted' OR c.id IS NOT NULL)
    ORDER BY s.id FOR UPDATE OF s
), woken AS (
    SELECT *, (sqlc.arg(mode) IN ('', 'app') OR claimed
        OR (error IS NULL AND (next_attempt IS NULL OR next_attempt > sqlc.arg(observed_at)))
        OR (sqlc.arg(mode) = 'shadow' AND (github_shadow_candidate IS NULL
            OR (candidate AND NOT github_shadow_candidate)))) AS wake
    FROM locked
), updated AS (
    UPDATE subscription s SET generation = s.generation + woken.wake::int,
        next_attempt = CASE WHEN s.error IS NOT NULL THEN s.next_attempt ELSE least(s.next_attempt, sqlc.arg(observed_at)) END,
        due_reason = CASE WHEN s.error IS NULL AND (s.next_attempt IS NULL OR s.next_attempt > sqlc.arg(observed_at))
            THEN 'wake' ELSE s.due_reason END,
        due_reason_at = CASE WHEN s.error IS NULL AND (s.next_attempt IS NULL OR s.next_attempt > sqlc.arg(observed_at))
            THEN sqlc.arg(observed_at) ELSE s.due_reason_at END,
        github_shadow_candidate = CASE WHEN sqlc.arg(mode) IN ('shadow', 'targeted')
            THEN coalesce(s.github_shadow_candidate, false) OR woken.candidate END
    FROM woken WHERE s.id = woken.id AND (woken.wake
        -- Promote an open comparison window without scheduling more work.
        OR (sqlc.arg(mode) = 'targeted' AND woken.candidate AND woken.github_shadow_candidate IS FALSE))
    RETURNING woken.wake, woken.next_attempt AS previous_next_attempt, woken.error AS previous_error
)
SELECT count(*) AS matched, count(*) FILTER (WHERE previous_error IS NULL
    AND (previous_next_attempt IS NULL OR previous_next_attempt > sqlc.arg(observed_at)::timestamptz)) AS scheduled FROM updated WHERE wake;
