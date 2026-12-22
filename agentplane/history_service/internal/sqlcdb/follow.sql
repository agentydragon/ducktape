-- name: FollowEntries :many
SELECT completion_cursor, payload FROM session_event_settlement WHERE session_event_settlement.session_id = $1 AND session_event_settlement.completion_cursor > sqlc.arg(after_cursor) AND session_event_settlement.completion_cursor <= sqlc.arg(through_cursor)
                ORDER BY completion_cursor LIMIT sqlc.arg(page_size);

-- name: FollowRemoved :many
SELECT removed.position, removed.first_cursor, removed.last_cursor
        FROM session_event_removed_range removed
        WHERE removed.session_id = $1 AND removed.position > $2
        AND EXISTS (SELECT FROM session_history h WHERE h.id = removed.session_id AND (sqlc.arg(unrestricted)::boolean OR
    (h.execution_identity_name, h.execution_identity_uid) IN
    (SELECT unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(uids)::text[]))))
        ORDER BY removed.position;
