-- name: CodeModePendingSessions :many
SELECT pending.session_id
FROM code_mode_cell pending
WHERE pending.claimed_at IS NULL AND pending.finished_at IS NULL
    AND (SELECT count(*) FROM code_mode_cell active
        WHERE active.session_id = pending.session_id AND active.claimed_at IS NOT NULL
            AND active.finished_at IS NULL AND active.lease_until > clock_timestamp()) < sqlc.arg(max_live)::bigint
GROUP BY pending.session_id
ORDER BY min(pending.created_at), pending.session_id
LIMIT sqlc.arg(scan_limit)::integer;

-- name: TryLockCodeModeSession :one
-- Use a separate statement before counting live cells, so the count sees
-- every claim that committed before the current transaction took the lock.
SELECT pg_try_advisory_xact_lock(hashtextextended(sqlc.arg(session_id)::text, 6217149424141))::bool;

-- name: CodeModeLiveCells :one
SELECT count(*) FROM code_mode_cell
WHERE session_id = $1 AND claimed_at IS NOT NULL AND finished_at IS NULL AND lease_until > clock_timestamp();

-- name: NextPendingCodeModeCell :one
SELECT c.cell_id, c.start_proto, rev.tools, json_build_array(c.session_id, c.cell_id)::text AS input_key
FROM code_mode_cell c JOIN code_mode_catalog rev ON rev.digest = c.catalog_digest
WHERE c.session_id = $1 AND c.claimed_at IS NULL AND c.finished_at IS NULL
ORDER BY c.created_at, c.cell_id
LIMIT 1 FOR UPDATE OF c SKIP LOCKED;

-- name: MarkCodeModeCellClaimed :one
UPDATE code_mode_cell SET claimed_at = clock_timestamp(), supervisor_incarnation = $3::uuid
WHERE session_id = $1 AND cell_id = $2
RETURNING extract(epoch FROM (claimed_at - created_at))::double precision AS queue_wait_seconds;

-- name: ReadCodeModeCallResult :one
SELECT result_proto FROM code_mode_call_result WHERE session_id = $1 AND cell_id = $2 AND seq = $3;

-- name: LockCodeModeValues :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(session_id)::text, 2904383322157));

-- name: CodeModeValueUsage :one
SELECT count(*) AS key_count,
    COALESCE(sum(octet_length(key) + octet_length(value::text)), 0)::bigint AS total_bytes,
    COALESCE(max(octet_length(key) + octet_length(value::text)) FILTER (WHERE key = $2), 0)::bigint AS replaced_bytes
FROM code_mode_value WHERE session_id = $1;

-- name: UpsertCodeModeValue :exec
INSERT INTO code_mode_value (session_id, key, value) VALUES ($1, $2, $3::json)
ON CONFLICT (session_id, key) DO UPDATE SET value = EXCLUDED.value;

-- name: ReadCodeModeValue :one
SELECT value FROM code_mode_value WHERE session_id = $1 AND key = $2;

-- name: InsertCodeModeEvent :exec
INSERT INTO code_mode_cell_event (session_id, cell_id, seq, kind, event_proto)
VALUES (sqlc.arg(session_id), sqlc.arg(cell_id), sqlc.arg(seq), sqlc.arg(kind), sqlc.arg(event_proto));

-- name: InsertCodeModeEvents :exec
INSERT INTO code_mode_cell_event (session_id, cell_id, seq, kind, event_proto)
SELECT sqlc.arg(session_id)::text, sqlc.arg(cell_id)::text, unnest(sqlc.arg(seqs)::bigint[]),
    unnest(sqlc.arg(kinds)::text[]), unnest(sqlc.arg(events)::bytea[]);

-- name: UpdateCodeModeEventCursor :exec
UPDATE code_mode_cell SET last_event_seq = sqlc.arg(last_event_seq), unread_output_bytes = sqlc.arg(unread_output_bytes)
WHERE session_id = sqlc.arg(session_id) AND cell_id = sqlc.arg(cell_id);

-- name: MarkCodeModeCellFinished :exec
UPDATE code_mode_cell SET finished_at = clock_timestamp(), last_event_seq = $3
WHERE session_id = $1 AND cell_id = $2;

-- name: CodeModeQueueSnapshot :one
SELECT count(*) AS pending_cells,
    coalesce(extract(epoch FROM (statement_timestamp() - min(created_at))), 0)::double precision AS oldest_seconds
FROM code_mode_cell WHERE claimed_at IS NULL AND finished_at IS NULL;
