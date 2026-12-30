-- name: SamplingDispatch :one
SELECT dispatch_turn_id, dispatch_sequence FROM sampler_intent
WHERE id = sqlc.arg(intent_id) AND conversation_id = sqlc.arg(conversation_id) AND effect_kind = 'sampling';

-- name: SamplingSources :many
SELECT source_sequence FROM sampler_intent_source WHERE intent_id = sqlc.arg(intent_id);

-- name: SamplingStartedItems :many
SELECT item_id FROM sampler_intent_started_item WHERE intent_id = sqlc.arg(intent_id);

-- Each distinct source and item needs only one insert attempt per batch.
-- name: RecordSamplingStartedItems :exec
WITH sources AS (
    INSERT INTO sampler_intent_source (intent_id, source_sequence)
    SELECT sqlc.arg(intent_id), distinct_sources.source_sequence
    FROM (SELECT DISTINCT unnest(sqlc.arg(sources)::bigint[]) AS source_sequence) distinct_sources
    ON CONFLICT DO NOTHING
), items AS (
    INSERT INTO sampler_intent_started_item (intent_id, item_id)
    SELECT sqlc.arg(intent_id), distinct_items.item_id FROM (SELECT DISTINCT unnest(sqlc.arg(item_ids)::text[]) AS item_id) distinct_items
    ON CONFLICT DO NOTHING
)
SELECT 1;

-- An empty turn matches the boundary parent outside a turn. NULL means evidence is missing.
-- name: RecordSamplingDispatch :execrows
UPDATE sampler_intent SET dispatch_turn_id = sqlc.arg(turn_id)::text, dispatch_sequence = sqlc.arg(dispatch_sequence)::integer
WHERE id = sqlc.arg(intent_id) AND effect_kind = 'sampling' AND result_json IS NULL AND result_proto IS NULL;

-- name: DeleteSamplingSources :exec
DELETE FROM sampler_intent_source WHERE intent_id = sqlc.arg(intent_id);

-- name: DeleteSamplingStartedItems :exec
DELETE FROM sampler_intent_started_item WHERE intent_id = sqlc.arg(intent_id);

-- name: ClearSamplingDispatch :exec
UPDATE sampler_intent SET dispatch_turn_id = NULL, dispatch_sequence = NULL WHERE id = sqlc.arg(intent_id);
