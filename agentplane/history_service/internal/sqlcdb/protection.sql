-- name: ProtectPrefix :exec
UPDATE session_history SET protected_through=$2 WHERE id=$1;

-- name: VerifyPrefix :one
SELECT LEAST(sqlc.arg(through_cursor)::bigint, min(first_cursor)-1)::bigint FROM (
        SELECT first_cursor FROM session_event_settled_range WHERE session_event_settled_range.session_id=$1 AND session_event_settled_range.last_cursor>$2 AND session_event_settled_range.first_cursor<=sqlc.arg(through_cursor)
        UNION ALL
        SELECT first_cursor FROM session_event_removed_range WHERE session_event_removed_range.session_id=$1 AND session_event_removed_range.last_cursor>$2 AND session_event_removed_range.first_cursor<=sqlc.arg(through_cursor)
    ) gaps;

-- name: Journal :one
SELECT last_cursor, feed_state, protected_through, (SELECT store_id FROM history_store)
        FROM session_history WHERE id=$1 AND writer_service_uri=$2 AND source_id=$3
        AND execution_identity_name=$4 AND execution_identity_uid=$5
        AND (environment_name=$6 OR environment_name IS NULL OR $6 IS NULL) AND environment_uid=$7;

-- name: LockJournal :one
SELECT last_cursor, feed_state, protected_through, (SELECT store_id FROM history_store)
        FROM session_history WHERE id=$1 AND writer_service_uri=$2 AND source_id=$3
        AND execution_identity_name=$4 AND execution_identity_uid=$5
        AND (environment_name=$6 OR environment_name IS NULL OR $6 IS NULL) AND environment_uid=$7 FOR UPDATE;
