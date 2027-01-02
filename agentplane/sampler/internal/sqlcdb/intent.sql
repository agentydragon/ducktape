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

-- Only a SQL NULL result is unresolved; an empty message settles the effect.
-- name: SettleProtoIntent :execrows
UPDATE sampler_intent SET result_proto = sqlc.arg(wire)::bytea
WHERE id = sqlc.arg(intent_id) AND effect_kind = sqlc.arg(kind)::text AND result_proto IS NULL;

-- name: SettleOwnedNestedIntent :execrows
UPDATE sampler_intent SET result_proto = sqlc.arg(wire)::bytea
WHERE id = sqlc.arg(intent_id) AND conversation_id = sqlc.arg(conversation_id)
    AND generation = sqlc.arg(owner_generation)::integer AND effect_kind = sqlc.arg(kind)::text
    AND result_proto IS NULL;

-- name: GetIntent :one
SELECT id, conversation_id, generation, effect_kind, request_proto, result_proto FROM sampler_intent
WHERE id = sqlc.arg(intent_id);

-- name: HasUnresolvedIntent :one
SELECT EXISTS (
    SELECT 1 FROM sampler_intent
    WHERE conversation_id = sqlc.arg(conversation_id) AND result_proto IS NULL
        AND (sqlc.arg(except_id)::text = '' OR id <> NULLIF(sqlc.arg(except_id)::text, '')::uuid)
);

-- A live cell under this owner can finish its tool and executor intents
-- independently of the provider request. Unrelated or stale work still blocks.
-- name: HasCompactionBlockingWork :one
SELECT (EXISTS (SELECT 1 FROM sampler_cell stale_legacy
        WHERE stale_legacy.conversation_id = sqlc.arg(conversation_id)::uuid
            AND stale_legacy.generation <> sqlc.arg(generation)::integer AND stale_legacy.status = 'live')
    OR EXISTS (SELECT 1 FROM sampler_intent i
        WHERE i.conversation_id = sqlc.arg(conversation_id)::uuid AND i.result_proto IS NULL
            AND (i.generation <> sqlc.arg(generation)::integer OR i.effect_kind NOT IN ('tool', 'executor')
                OR NOT (EXISTS (SELECT 1 FROM sampler_cell live_legacy
                    WHERE live_legacy.conversation_id = i.conversation_id
                        AND live_legacy.generation = i.generation AND live_legacy.status = 'live')
                    OR (i.effect_kind = 'tool' AND EXISTS (
                        SELECT 1 FROM code_mode_call_intent link
                        JOIN code_mode_cell worker USING (session_id, cell_id)
                        JOIN sampler_session session ON session.id = worker.session_id
                        WHERE link.intent_id = i.id AND session.conversation_id = i.conversation_id
                            AND worker.finished_at IS NULL AND worker.lease_until > clock_timestamp()))
                    OR (i.effect_kind = 'executor' AND EXISTS (
                        SELECT 1 FROM sampler_nested_execution nested
                        -- Pool cell IDs use pg-<origin intent UUID>. The Session join
                        -- below also checks that the cell belongs to this conversation.
                        JOIN code_mode_cell worker ON worker.cell_id = nested.cell_id
                        JOIN sampler_session session ON session.id = worker.session_id
                        WHERE nested.intent_id = i.id AND nested.conversation_id = i.conversation_id
                            AND nested.generation = i.generation AND session.conversation_id = i.conversation_id
                            AND worker.finished_at IS NULL AND worker.lease_until > clock_timestamp()))))))::bool;

-- name: HasLivePoolCellForNestedEffect :one
SELECT EXISTS (
    SELECT 1 FROM code_mode_cell c JOIN sampler_session s ON s.id = c.session_id
    WHERE s.conversation_id = sqlc.arg(conversation_id) AND c.cell_id = sqlc.arg(cell_id)
        AND c.finished_at IS NULL AND c.lease_holder IS NOT NULL AND c.lease_until > clock_timestamp()
);
