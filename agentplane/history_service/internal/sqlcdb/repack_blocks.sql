-- name: InsertRawFrame :exec
INSERT INTO session_event(session_id,cursor,kind,payload,compactable)
        VALUES($1,$2,$3,$4,false);

-- name: InventoryBlocks :many
SELECT first_cursor,last_cursor,kind,cursors,sizes,payload,pg_column_size(payload)
        FROM session_event_block ORDER BY session_id,first_cursor;

-- name: RawInventory :one
SELECT count(*),COALESCE(sum(pg_column_size(payload)),0)::bigint AS total FROM session_event;

-- name: HistoryCount :one
SELECT count(*) FROM session_history;
