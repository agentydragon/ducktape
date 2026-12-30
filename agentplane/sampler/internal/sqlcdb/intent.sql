-- name: InsertIntent :exec
INSERT INTO sampler_intent (id, conversation_id, generation, effect_kind, request_json)
VALUES (sqlc.arg(intent_id), sqlc.arg(conversation_id), sqlc.arg(generation), sqlc.arg(kind)::text, sqlc.arg(request)::text::json);

-- name: InsertProtoIntent :exec
INSERT INTO sampler_intent (id, conversation_id, generation, effect_kind, request_proto)
VALUES (sqlc.arg(intent_id), sqlc.arg(conversation_id), sqlc.arg(generation), sqlc.arg(kind)::text, sqlc.arg(request)::bytea);

-- name: InsertToolDispatch :exec
INSERT INTO sampler_tool_dispatch (conversation_id, call_id, intent_id, generation)
VALUES (sqlc.arg(conversation_id), sqlc.arg(call_id), sqlc.arg(intent_id), sqlc.arg(generation));

-- name: InsertNestedExecution :exec
INSERT INTO sampler_nested_execution (intent_id, conversation_id, generation, cell_id)
VALUES (sqlc.arg(intent_id), sqlc.arg(conversation_id), sqlc.arg(generation), sqlc.arg(cell_id));

-- Only the owner-fenced success path knows the producing attempt. The replacement and boundary include
-- notices drained during adoption.
-- name: AdoptCompaction :exec
WITH adopted AS (
    INSERT INTO sampler_compaction_adoption (conversation_id, intent_id, source_context_id, replacement_context_id,
        transcript_sequence, transcript_context_id, turn_complete)
    VALUES (sqlc.arg(conversation_id), sqlc.arg(intent_id), sqlc.narg(source_context_id), sqlc.arg(replacement_context_id),
        sqlc.arg(transcript_sequence), sqlc.narg(transcript_context_id), sqlc.arg(turn_complete))
    RETURNING conversation_id, intent_id
)
UPDATE sampler_conversation c SET current_adoption_id = a.intent_id FROM adopted a WHERE c.id = a.conversation_id;

-- A raw SQL NULL is the only unresolved state; a JSON null settles the effect.
-- name: SettleOpaqueIntent :execrows
UPDATE sampler_intent SET result_json = sqlc.arg(wire)::text::json WHERE id = sqlc.arg(intent_id) AND result_json IS NULL AND result_proto IS NULL;

-- name: SettleProtoIntent :execrows
UPDATE sampler_intent SET result_proto = sqlc.arg(wire)::bytea
WHERE id = sqlc.arg(intent_id) AND effect_kind = sqlc.arg(kind)::text AND result_json IS NULL AND result_proto IS NULL;

-- Keep any retained input from an older attempt that differs from its recipe.
-- name: GetIntent :one
SELECT i.id, i.conversation_id, i.generation, i.effect_kind, COALESCE(i.request_json, r.request_json) AS request, i.request_proto,
    i.result_json
FROM sampler_intent i
LEFT JOIN sampler_provider_attempt a ON a.intent_id = i.id
LEFT JOIN sampler_request_recipe r ON (r.step_id, r.recipe_id) = (a.step_id, a.recipe_id)
WHERE i.id = sqlc.arg(intent_id);

-- name: HasUnresolvedIntent :one
SELECT EXISTS (
    SELECT 1 FROM sampler_intent
    WHERE conversation_id = sqlc.arg(conversation_id) AND result_json IS NULL AND result_proto IS NULL
        AND (sqlc.arg(except_id)::text = '' OR id <> NULLIF(sqlc.arg(except_id)::text, '')::uuid)
);

-- A live cell under this owner can finish its tool and executor intents independently of the provider
-- request. Older work may have lost its host.
-- name: HasCompactionBlockingWork :one
SELECT (EXISTS (SELECT 1 FROM sampler_cell c
        WHERE c.conversation_id = sqlc.arg(conversation_id) AND c.generation <> sqlc.arg(generation) AND c.status = 'live')
    OR EXISTS (SELECT 1 FROM sampler_intent i WHERE i.conversation_id = sqlc.arg(conversation_id) AND i.result_json IS NULL AND i.result_proto IS NULL
        AND (i.generation <> sqlc.arg(generation) OR i.effect_kind NOT IN ('tool', 'executor')
            OR NOT EXISTS (SELECT 1 FROM sampler_cell c
                WHERE c.conversation_id = sqlc.arg(conversation_id) AND c.generation = sqlc.arg(generation) AND c.status = 'live'))))::bool;
