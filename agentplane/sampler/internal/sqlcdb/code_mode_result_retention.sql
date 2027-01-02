-- name: CodeModeRetentionSessions :many
SELECT DISTINCT session_id
FROM code_mode_cell
WHERE finished_at IS NOT NULL AND result_collected_at IS NULL AND result_expired_at IS NULL
    AND session_id > sqlc.arg(after_session)
ORDER BY session_id
LIMIT sqlc.arg(batch_sessions)::integer;

-- name: LockCodeModeRetentionSession :one
-- Begin a wait and commit its reply under this same conversation lock.
SELECT (c.pending_intent_kind IS DISTINCT FROM 'cell')::bool AS can_expire
FROM sampler_conversation c
JOIN sampler_session s ON s.conversation_id = c.id
WHERE s.id = $1
FOR UPDATE OF c SKIP LOCKED;

-- name: RetireCodeModeResults :many
WITH finished_cells AS (
    SELECT c.*,
        (c.last_event_seq > 0 AND c.read_event_seq = c.last_event_seq
            AND c.unread_output_bytes = 0)::bool AS delivered
    FROM code_mode_cell c
    WHERE c.session_id = sqlc.arg(session_id) AND c.finished_at IS NOT NULL
        AND c.result_collected_at IS NULL AND c.result_expired_at IS NULL
), payloads AS (
    SELECT c.cell_id, c.finished_at, c.delivered,
        EXISTS (
            -- Terminal cells cannot prepare another call. Only a call with
            -- a durable intent still awaiting settlement can block retirement.
            SELECT 1 FROM code_mode_call_intent l
            JOIN sampler_intent i ON i.id = l.intent_id
            WHERE (l.session_id, l.cell_id) = (c.session_id, c.cell_id) AND i.result_proto IS NULL
        ) AS unsettled,
        (CASE WHEN c.delivered THEN 0 ELSE octet_length(c.start_proto)::bigint
            + (SELECT COALESCE(sum(octet_length(e.event_proto)), 0)
                FROM code_mode_cell_event e WHERE (e.session_id, e.cell_id) = (c.session_id, c.cell_id))
            + (SELECT COALESCE(sum(octet_length(r.result_proto)), 0)
                FROM code_mode_call_result r WHERE (r.session_id, r.cell_id) = (c.session_id, c.cell_id)) END)::bigint AS payload_bytes
    FROM finished_cells c
), retained AS (
    SELECT c.*, sum(c.payload_bytes)
        OVER (ORDER BY c.finished_at DESC, c.cell_id DESC ROWS UNBOUNDED PRECEDING) AS bytes_from_newest
    FROM payloads c
), oldest_unsettled AS MATERIALIZED (
    -- This one row determines whether any older result blocks byte eviction.
    SELECT finished_at, cell_id FROM retained
    WHERE unsettled AND NOT delivered
    ORDER BY finished_at, cell_id
    LIMIT 1
), victims AS (
    SELECT c.cell_id, c.delivered, c.payload_bytes,
        (c.finished_at <= statement_timestamp() - make_interval(secs => sqlc.arg(retention_seconds)::double precision))::bool AS aged
    FROM retained c
    WHERE NOT c.unsettled AND (
        c.delivered
        OR c.finished_at <= statement_timestamp() - make_interval(secs => sqlc.arg(retention_seconds)::double precision)
        OR (
            c.bytes_from_newest > sqlc.arg(session_bytes)::bigint
            AND NOT EXISTS (SELECT 1 FROM oldest_unsettled older
                WHERE (older.finished_at, older.cell_id) < (c.finished_at, c.cell_id))
        )
    )
    ORDER BY c.finished_at, c.cell_id
    LIMIT sqlc.arg(batch_cells)::integer
)
UPDATE code_mode_cell AS c
SET result_expired_at = CASE WHEN NOT victims.delivered THEN statement_timestamp() END,
    result_collected_at = CASE WHEN victims.delivered THEN statement_timestamp() END,
    start_proto = NULL, catalog_digest = NULL, unread_output_bytes = 0
FROM victims
WHERE c.session_id = sqlc.arg(session_id) AND c.cell_id = victims.cell_id
    AND c.result_collected_at IS NULL AND c.result_expired_at IS NULL
RETURNING c.cell_id, (c.result_expired_at IS NOT NULL)::bool AS expired,
    victims.aged::bool AS aged, victims.payload_bytes::bigint AS payload_bytes;

-- name: DeleteRetiredCodeModeEvents :exec
DELETE FROM code_mode_cell_event AS e
USING code_mode_cell AS c
WHERE c.session_id = sqlc.arg(session_id) AND c.cell_id = ANY(sqlc.arg(cell_ids)::text[])
    AND (c.result_expired_at IS NOT NULL OR c.result_collected_at IS NOT NULL)
    AND (e.session_id, e.cell_id) = (c.session_id, c.cell_id);
