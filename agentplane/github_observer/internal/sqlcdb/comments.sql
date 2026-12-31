-- name: EnsureCommentRefresh :exec
INSERT INTO github_comment_refresh
        (app_id, installation_id, repository_id, subject_kind, subject_key, event, generation)
        VALUES ($1,$2,$3,$4,$5,$6,0) ON CONFLICT DO NOTHING;

-- name: CommentSince :one
SELECT greatest(
        coalesce((SELECT min(github_comments_since) FROM subscription WHERE subscription.github_app_id = $1 AND github_installation_id = $2 AND github_repository_id = $3
                AND github_subject_kind = $4 AND github_subject_key = $5
                AND expires_at > now()), now()),
        last_success_at - make_interval(secs => $7))::timestamptz
        FROM github_comment_refresh WHERE github_comment_refresh.app_id = $1 AND github_comment_refresh.installation_id = $2
        AND github_comment_refresh.repository_id = $3 AND subject_kind = $4 AND github_comment_refresh.subject_key = $5 AND github_comment_refresh.event = $6;

-- name: RecordCommentWebhook :one
WITH marker AS (
        INSERT INTO github_comment_event
            (app_id, installation_id, repository_id, pull_request_number, event, comment_id, updated_at, body_digest)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING
    )
    SELECT least(created_at, updated_at)::timestamptz FROM github_comment_event WHERE github_comment_event.app_id = $1 AND github_comment_event.installation_id = $2
        AND github_comment_event.repository_id = $3 AND github_comment_event.pull_request_number = $4 AND github_comment_event.event = $5 AND github_comment_event.comment_id = $6
        AND github_comment_event.updated_at = $7 AND github_comment_event.body_digest = $8 AND payload IS NOT NULL;

-- name: CompleteComments :many
INSERT INTO github_comment_event
            (app_id, installation_id, repository_id, pull_request_number, event, comment_id, updated_at, body_digest, payload, payload_proto)
            SELECT $1,$2,$3,$4,$5,c.id,c.updated_at,c.digest,c.payload::json,c.payload_proto
            FROM (SELECT unnest(sqlc.arg(comment_ids)::bigint[]) AS id, unnest(sqlc.arg(times)::timestamptz[]) AS updated_at, unnest(sqlc.arg(digests)::bytea[]) AS digest, unnest(sqlc.arg(payloads)::text[]) AS payload, unnest(sqlc.arg(protos)::bytea[]) AS payload_proto) AS c
            ON CONFLICT DO NOTHING RETURNING updated_at;
