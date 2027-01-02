-- name: InsertCodeModeCatalog :exec
INSERT INTO code_mode_catalog (digest, tools) VALUES ($1, $2)
ON CONFLICT (digest) DO NOTHING;

-- name: LockCodeModeCatalog :one
-- A concurrent collection can delete an unreferenced catalog. A key-share
-- lock holds it from the time we find it until our cell references it.
SELECT digest FROM code_mode_catalog WHERE digest = $1 FOR KEY SHARE;

-- name: InsertCodeModeStart :execrows
INSERT INTO code_mode_cell (session_id, cell_id, origin_intent_id, catalog_digest, start_proto)
VALUES (sqlc.arg(session_id), sqlc.arg(cell_id), sqlc.arg(origin_intent_id)::uuid,
    sqlc.arg(catalog_digest)::text, sqlc.arg(start_proto)::bytea)
ON CONFLICT (session_id, cell_id) DO NOTHING;

-- name: CodeModeCellExists :one
SELECT EXISTS(SELECT 1 FROM code_mode_cell WHERE session_id = $1 AND cell_id = $2);

-- name: ReadCodeModeCellStart :one
SELECT start_proto, origin_intent_id,
    (result_collected_at IS NOT NULL)::bool AS collected, (result_expired_at IS NOT NULL)::bool AS expired
FROM code_mode_cell WHERE session_id = $1 AND cell_id = $2;

-- name: ReadCodeModeCellObservation :one
SELECT read_event_seq, last_event_seq, (finished_at IS NOT NULL)::bool AS finished,
    (result_collected_at IS NOT NULL)::bool AS collected, (result_expired_at IS NOT NULL)::bool AS expired
FROM code_mode_cell WHERE session_id = $1 AND cell_id = $2;

-- name: RequestCodeModeCellCancellation :exec
UPDATE code_mode_cell SET cancel_requested = true
WHERE session_id = $1 AND cell_id = $2 AND finished_at IS NULL AND NOT cancel_requested;

-- name: ReadCodeModeCellEvents :many
SELECT seq, event_proto FROM code_mode_cell_event
WHERE session_id = sqlc.arg(session_id) AND cell_id = sqlc.arg(cell_id) AND seq > sqlc.arg(after_seq)::bigint
    AND seq <= sqlc.arg(through_seq)::bigint
ORDER BY seq
LIMIT sqlc.arg(max_events)::integer;

-- name: LockCodeModeCursor :one
SELECT read_event_seq, unread_output_bytes, last_event_seq,
    (result_collected_at IS NOT NULL OR result_expired_at IS NOT NULL)::bool AS retired
FROM code_mode_cell WHERE session_id = $1 AND cell_id = $2 FOR UPDATE;

-- name: ReadCodeModeObservedEvents :many
SELECT seq, event_proto FROM code_mode_cell_event
WHERE session_id = sqlc.arg(session_id) AND cell_id = sqlc.arg(cell_id)
    AND seq > sqlc.arg(after_seq)::bigint AND seq <= sqlc.arg(through_seq)::bigint
ORDER BY seq;

-- name: AdvanceCodeModeCursor :exec
UPDATE code_mode_cell SET read_event_seq = sqlc.arg(read_event_seq), unread_output_bytes = sqlc.arg(unread_output_bytes)
WHERE session_id = sqlc.arg(session_id) AND cell_id = sqlc.arg(cell_id);

-- name: InsertCodeModeCallAnswer :execrows
INSERT INTO code_mode_call_result (session_id, cell_id, seq, result_proto)
SELECT e.session_id, e.cell_id, e.seq, sqlc.arg(result_proto)::bytea
FROM code_mode_cell_event e
WHERE e.session_id = sqlc.arg(session_id) AND e.cell_id = sqlc.arg(cell_id)
    AND e.seq = sqlc.arg(seq) AND e.kind = 'call'
ON CONFLICT (session_id, cell_id, seq) DO NOTHING;

-- name: ListUnansweredCodeModeCalls :many
SELECT e.cell_id, e.seq, e.event_proto
FROM code_mode_cell_event e
LEFT JOIN code_mode_call_result r ON (r.session_id, r.cell_id, r.seq) = (e.session_id, e.cell_id, e.seq)
WHERE e.session_id = $1 AND e.kind = 'call' AND r.seq IS NULL
ORDER BY e.cell_id, e.seq
LIMIT $2;

-- name: LockCodeModeToolCall :one
-- Hold the cell lock until the intent commits so cancellation or finish cannot pass admission.
SELECT e.event_proto, c.origin_intent_id, COALESCE(i.intent_id::text, '')::text AS intent_id,
    (c.finished_at IS NOT NULL)::bool AS finished,
    (r.seq IS NULL AND NOT c.cancel_requested AND c.finished_at IS NULL
        AND c.lease_holder IS NOT NULL AND c.lease_until > clock_timestamp())::bool AS dispatch_allowed
FROM code_mode_cell_event e
JOIN code_mode_cell c ON (c.session_id, c.cell_id) = (e.session_id, e.cell_id)
LEFT JOIN code_mode_call_intent i ON (i.session_id, i.cell_id, i.seq) = (e.session_id, e.cell_id, e.seq)
LEFT JOIN code_mode_call_result r ON (r.session_id, r.cell_id, r.seq) = (e.session_id, e.cell_id, e.seq)
WHERE e.session_id = sqlc.arg(session_id) AND e.cell_id = sqlc.arg(cell_id) AND e.seq = sqlc.arg(seq)
    AND e.kind = 'call'
FOR UPDATE OF c;

-- name: LockCodeModeToolSettlement :one
-- Read the linked evidence under the same owner and cell fence used to write the reply.
SELECT COALESCE(l.intent_id::text, '')::text AS linked_intent_id,
    COALESCE(i.conversation_id = sqlc.arg(conversation_id) AND i.effect_kind = 'tool', false)::bool AS valid_intent,
    i.result_proto AS previous_evidence,
    (c.finished_at IS NOT NULL)::bool AS finished
FROM code_mode_cell_event e
JOIN code_mode_cell c ON (c.session_id, c.cell_id) = (e.session_id, e.cell_id)
LEFT JOIN code_mode_call_intent l ON (l.session_id, l.cell_id, l.seq) = (e.session_id, e.cell_id, e.seq)
LEFT JOIN sampler_intent i ON i.id = l.intent_id
WHERE e.session_id = sqlc.arg(session_id) AND e.cell_id = sqlc.arg(cell_id) AND e.seq = sqlc.arg(seq)
    AND e.kind = 'call'
FOR UPDATE OF c;

-- name: LinkCodeModeToolIntent :exec
INSERT INTO code_mode_call_intent (session_id, cell_id, seq, intent_id) VALUES ($1, $2, $3, $4);

-- name: ListFencedCodeModeCallsInFinishedCells :many
SELECT l.cell_id, l.seq, i.id AS intent_id
FROM code_mode_call_intent l
JOIN sampler_intent i ON i.id = l.intent_id
JOIN code_mode_cell c ON (c.session_id, c.cell_id) = (l.session_id, l.cell_id)
WHERE l.session_id = sqlc.arg(session_id) AND i.conversation_id = sqlc.arg(conversation_id)
    AND i.effect_kind = 'tool' AND i.generation < sqlc.arg(owner_generation)::integer
    AND i.result_proto IS NULL AND c.finished_at IS NOT NULL
ORDER BY l.cell_id, l.seq
LIMIT sqlc.arg(batch_limit);

-- name: LockLostCodeModeCells :many
SELECT cell_id, last_event_seq FROM code_mode_cell
WHERE session_id = $1 AND claimed_at IS NOT NULL AND lease_until <= clock_timestamp() AND finished_at IS NULL
ORDER BY lease_until, cell_id
LIMIT $2 FOR UPDATE SKIP LOCKED;

-- name: AppendLostCodeModeCellEvent :exec
INSERT INTO code_mode_cell_event (session_id, cell_id, seq, kind, event_proto)
VALUES (sqlc.arg(session_id), sqlc.arg(cell_id), sqlc.arg(seq), 'finished', sqlc.arg(event_proto));

-- name: FinishLostCodeModeCell :exec
UPDATE code_mode_cell SET lease_holder = NULL, finished_at = clock_timestamp(), last_event_seq = $3
WHERE session_id = $1 AND cell_id = $2;

-- name: HasCodeModeWork :one
-- Match the live, pending and call partial indexes separately. A call event's
-- foreign key already guarantees that its cell exists.
-- Keep this predicate in sync with the pool branches in RecoverableSessions and OwnedWork.
SELECT (EXISTS (
    SELECT 1 FROM code_mode_cell c WHERE c.session_id = $1 AND c.claimed_at IS NOT NULL AND c.finished_at IS NULL
) OR EXISTS (
    SELECT 1 FROM code_mode_cell c WHERE c.session_id = $1 AND c.claimed_at IS NULL AND c.finished_at IS NULL
) OR EXISTS (
    SELECT 1 FROM code_mode_cell_event e WHERE e.session_id = $1 AND e.kind = 'call'
        AND NOT EXISTS (SELECT 1 FROM code_mode_call_result a
            WHERE a.session_id = e.session_id AND a.cell_id = e.cell_id AND a.seq = e.seq)
))::bool AS has_work;

-- name: PendingCodeModeCell :one
SELECT cell.cell_id FROM sampler_conversation c
JOIN sampler_session s ON s.conversation_id = c.id
JOIN code_mode_cell cell ON cell.session_id = s.id AND cell.origin_intent_id = c.pending_intent_id
WHERE c.id = $1 AND c.pending_intent_kind = 'cell'
ORDER BY cell.cell_id LIMIT 1;

-- name: RequestSessionCodeModeCancellation :exec
UPDATE code_mode_cell SET cancel_requested = true
WHERE session_id = $1 AND finished_at IS NULL AND NOT cancel_requested;
