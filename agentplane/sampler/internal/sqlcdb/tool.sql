-- name: InsertToolCalls :execrows
-- Compaction can revisit calls already stored at acceptance; the caller verifies their provenance on conflict.
INSERT INTO sampler_tool_call (conversation_id, call_id, encoding, source_record)
SELECT sqlc.arg(conversation_id)::uuid, unnest(sqlc.arg(call_ids)::bytea[]), unnest(sqlc.arg(encodings)::text[]),
    unnest(sqlc.arg(source_records)::bigint[])
ON CONFLICT (conversation_id, call_id) DO NOTHING;

-- name: InsertToolOutputs :exec
INSERT INTO sampler_tool_output (conversation_id, call_id, source_record, output_kind)
SELECT sqlc.arg(conversation_id)::uuid, unnest(sqlc.arg(call_ids)::bytea[]), unnest(sqlc.arg(source_records)::bigint[]),
    unnest(sqlc.arg(output_kinds)::text[]);

-- name: ToolCalls :many
SELECT call_id, encoding, source_record FROM sampler_tool_call
WHERE conversation_id = sqlc.arg(conversation_id) AND call_id = ANY(sqlc.arg(call_ids)::bytea[]);

-- name: LinkCellToToolCall :execrows
UPDATE sampler_tool_dispatch SET cell_id = sqlc.arg(cell_id)::text, starts_cell = sqlc.arg(starts_cell)
WHERE conversation_id = sqlc.arg(conversation_id) AND call_id = sqlc.arg(call_id) AND generation = sqlc.arg(generation)
    AND (cell_id IS NULL OR (cell_id = sqlc.arg(cell_id)::text AND starts_cell = sqlc.arg(starts_cell)));

-- name: InsertNotification :exec
INSERT INTO sampler_notification (conversation_id, call_id, cell_id, text)
VALUES (sqlc.arg(conversation_id), sqlc.arg(call_id), sqlc.arg(cell_id), sqlc.arg(text));

-- name: HasNotification :one
SELECT EXISTS (SELECT 1 FROM sampler_notification WHERE conversation_id = sqlc.arg(conversation_id));

-- name: DrainNotifications :many
WITH drained AS (
    DELETE FROM sampler_notification WHERE conversation_id = sqlc.arg(conversation_id)
    RETURNING sequence, call_id, cell_id, text
)
SELECT sequence, call_id, cell_id, text FROM drained ORDER BY sequence;
