-- name: RecordDelivery :exec
INSERT INTO github_subscription_delivery (subscription_id, delivery_position)
                VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: Deliveries :many
WITH candidate AS MATERIALIZED (
 SELECT ds.delivery_position AS position FROM github_delivery_subject ds
 WHERE ds.repository_id=sqlc.arg(repo)::bigint AND ds.kind=sqlc.arg(kind)::text AND ds.subject_key=sqlc.arg(subject)::text
 AND sqlc.arg(kind)::text <> 'commit'
 AND ds.delivery_position > (SELECT github_start_position FROM subscription WHERE subscription.id=sqlc.arg(watch)::uuid)
 UNION
 SELECT ci.position FROM github_subject_revision r
 JOIN github_delivery ci ON ci.app_id=sqlc.arg(app)::bigint AND ci.repository_id=r.repository_id AND ci.head_sha=r.sha
 WHERE r.repository_id=sqlc.arg(repo) AND r.kind=sqlc.arg(kind) AND r.subject_key=sqlc.arg(subject)
 AND ci.event=ANY(sqlc.arg(ci_events)::text[])
 AND ci.position > (SELECT github_start_position FROM subscription WHERE subscription.id=sqlc.arg(watch))
)
SELECT d.position,d.app_id,d.delivery_id,d.repository_id,d.event,d.action,d.fact_json,d.fact_proto,d.received_at,
 CASE WHEN updated.at BETWEEN d.received_at - interval '1 day' AND d.received_at THEN updated.at ELSE d.received_at END::timestamptz AS provider_time,
 (coalesce(updated.at BETWEEN d.received_at - interval '1 day' AND d.received_at,false))::boolean AS has_provider_time
FROM candidate c JOIN github_delivery d ON d.position=c.position
CROSS JOIN LATERAL (SELECT CASE WHEN d.fact_proto IS NOT NULL THEN d.provider_updated_at ELSE (CASE d.event
        WHEN 'pull_request' THEN github_legacy_projection(d.fact_json) #>> '{pull_request,updated_at}'
        WHEN 'issue_comment' THEN github_legacy_projection(d.fact_json) #>> '{comment,updated_at}'
        WHEN 'pull_request_review_comment' THEN github_legacy_projection(d.fact_json) #>> '{comment,updated_at}'
        WHEN 'issues' THEN github_legacy_projection(d.fact_json) #>> '{issue,updated_at}'
        WHEN 'check_run' THEN github_legacy_projection(d.fact_json) #>> '{check_run,updated_at}'
        WHEN 'check_suite' THEN github_legacy_projection(d.fact_json) #>> '{check_suite,updated_at}'
        WHEN 'workflow_run' THEN github_legacy_projection(d.fact_json) #>> '{workflow_run,updated_at}'
        WHEN 'status' THEN github_legacy_projection(d.fact_json) ->> 'updated_at'
    END)::timestamptz END AS at) updated
WHERE d.app_id=sqlc.arg(app) AND d.repository_id=sqlc.arg(repo) AND d.installation_id=sqlc.arg(installation)::bigint
 AND (d.fact_proto IS NOT NULL OR json_typeof(d.fact_json)<>'null')
 AND (d.event=ANY(sqlc.arg(events)::text[]) OR (d.event,d.action) IN
    (SELECT unnest(sqlc.arg(action_events)::text[]),unnest(sqlc.arg(actions)::text[])))
 AND (sqlc.arg(kind)<>'pull_request' OR (
    (NOT (d.event=ANY(sqlc.arg(comments)::text[])) OR d.comment_covered_through IS NULL OR
        d.comment_covered_through < (SELECT github_comments_since FROM subscription WHERE subscription.id=sqlc.arg(watch)))
    AND NOT (d.event='pull_request_review' AND d.pr_normalized)
    AND NOT (d.event='pull_request' AND d.pr_normalized AND
        (d.event=ANY(sqlc.arg(events)::text[]) OR d.action=d.pr_normalized_action))
    AND NOT (d.commit_normalized AND d.event=ANY(sqlc.arg(normalized)::text[]))))
 AND NOT EXISTS (SELECT 1 FROM github_subscription_delivery given
    WHERE given.subscription_id=sqlc.arg(watch) AND given.delivery_position=d.position)
ORDER BY d.position LIMIT sqlc.arg(page_size)::int;
