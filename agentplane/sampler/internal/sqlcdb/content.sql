-- name: GetContent :one
SELECT kind, payload FROM sampler_content WHERE id = $1;

-- name: ContentBatch :many
SELECT id, kind, payload FROM sampler_content WHERE id = ANY(sqlc.arg(ids)::text[]);

-- name: ExistingContent :many
SELECT id FROM sampler_content WHERE id = ANY(sqlc.arg(ids)::text[]);

-- name: InsertContent :exec
INSERT INTO sampler_content (id, kind, payload)
SELECT unnest(sqlc.arg(ids)::text[]), unnest(sqlc.arg(kinds)::text[]), unnest(sqlc.arg(payloads)::bytea[])
ON CONFLICT (id) DO NOTHING;

-- name: InsertContextItems :exec
INSERT INTO sampler_context (id, api, parent_id, content_id, item_count)
SELECT batch.id, sqlc.arg(api)::text, NULLIF(batch.parent, ''), batch.content, sqlc.arg(prefix_count)::bigint + batch.ordinal
FROM (SELECT unnest(sqlc.arg(ids)::text[]) AS id, unnest(sqlc.arg(parents)::text[]) AS parent,
    unnest(sqlc.arg(contents)::text[]) AS content, generate_subscripts(sqlc.arg(ids)::text[], 1) AS ordinal) AS batch
ON CONFLICT (id) DO NOTHING;

-- name: ContextExists :one
SELECT EXISTS (SELECT 1 FROM sampler_context WHERE id = $1);

-- name: StoredContextPrefix :one
SELECT COALESCE(max(candidate.ordinal), 0)::bigint
FROM unnest(sqlc.arg(ids)::text[]) WITH ORDINALITY AS candidate(id, ordinal)
JOIN sampler_context USING (id);

-- Every context read selects the columns of ContextChain.
-- name: ContextChain :many
WITH RECURSIVE prefix AS (
    SELECT s.id, s.api, s.parent_id, s.content_id, s.item_count FROM sampler_context s WHERE s.id = $1
    UNION ALL
    SELECT c.id, c.api, c.parent_id, c.content_id, c.item_count
    FROM sampler_context c JOIN prefix p ON c.id = p.parent_id AND c.item_count = p.item_count - 1 AND c.api = p.api
)
SELECT prefix.id, prefix.api, COALESCE(prefix.parent_id, '')::text AS parent_id, prefix.content_id, prefix.item_count,
    0::bigint AS parent_count
FROM prefix ORDER BY prefix.item_count;

-- name: TranscriptContextAfter :many
SELECT c.id, c.api, COALESCE(c.parent_id, '')::text AS parent_id, c.content_id, c.item_count,
    (CASE WHEN r.sequence = sqlc.arg(boundary_count)::bigint THEN COALESCE((
        SELECT p.item_count FROM sampler_context p WHERE p.id = c.parent_id AND p.api = c.api
    ), 0) ELSE 0 END)::bigint AS parent_count
FROM sampler_transcript_record r JOIN sampler_context c ON c.id = r.context_id AND c.item_count = r.sequence
WHERE r.conversation_id = sqlc.arg(conversation_id) AND c.api = sqlc.arg(api)::text
    AND r.sequence BETWEEN sqlc.arg(boundary_count)::bigint AND (SELECT h.item_count FROM sampler_context h WHERE h.id = sqlc.arg(head)::text)
ORDER BY r.sequence;

-- name: TranscriptRecord :one
SELECT c.id, c.api, COALESCE(c.parent_id, '')::text AS parent_id, c.content_id, COALESCE(p.context_id, '')::text AS previous_id
FROM sampler_transcript_record r JOIN sampler_context c ON c.id = r.context_id
LEFT JOIN sampler_transcript_record p ON p.conversation_id = r.conversation_id AND p.sequence = r.sequence - 1
WHERE r.conversation_id = sqlc.arg(conversation_id) AND r.sequence = sqlc.arg(sequence) AND c.item_count = r.sequence;

-- name: ContextExtends :one
WITH RECURSIVE chain AS (
    SELECT s.id, s.parent_id, s.item_count, b.item_count AS base_count
    FROM sampler_context s JOIN sampler_context b ON b.id = sqlc.arg(base_id)::text
    WHERE s.id = sqlc.arg(current_id)::text AND s.item_count >= b.item_count
    UNION ALL
    -- Each parent has one fewer record. Ancestors below the base's depth cannot match it.
    SELECT p.id, p.parent_id, p.item_count, c.base_count
    FROM sampler_context p JOIN chain c ON p.id = c.parent_id AND p.item_count = c.item_count - 1
    WHERE c.item_count > c.base_count
)
SELECT EXISTS (SELECT 1 FROM chain WHERE chain.id = sqlc.arg(base_id)::text);

-- name: ContextItemCount :one
SELECT item_count FROM sampler_context WHERE id = $1;

-- name: ContextHead :one
SELECT c.api, COALESCE(c.parent_id, '')::text AS parent_id, c.content_id, c.item_count, COALESCE(p.item_count, 0)::bigint AS parent_count
FROM sampler_context c LEFT JOIN sampler_context p ON p.id = c.parent_id AND p.api = c.api WHERE c.id = $1;
