-- name: RecordDelivery :exec
INSERT INTO github_subscription_delivery (subscription_id, delivery_position)
                VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: Deliveries :many
-- position > github_start_position and ORDER BY position are sound only because receiptLock
-- (ingest.go) serializes position allocation through commit: identity values are assigned at
-- INSERT, so without that serialization a later position could commit first and a subscription
-- starting between the two commits would miss the earlier delivery.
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
SELECT d.position,d.app_id,d.delivery_id,d.repository_id,d.event,d.action,d.fact_proto,d.received_at,
 CASE WHEN d.provider_updated_at BETWEEN d.received_at - interval '1 day' AND d.received_at THEN d.provider_updated_at ELSE d.received_at END::timestamptz AS provider_time,
 (coalesce(d.provider_updated_at BETWEEN d.received_at - interval '1 day' AND d.received_at,false))::boolean AS has_provider_time
FROM candidate c JOIN github_delivery d ON d.position=c.position
WHERE d.app_id=sqlc.arg(app) AND d.repository_id=sqlc.arg(repo) AND d.installation_id=sqlc.arg(installation)::bigint
 AND d.fact_proto IS NOT NULL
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
