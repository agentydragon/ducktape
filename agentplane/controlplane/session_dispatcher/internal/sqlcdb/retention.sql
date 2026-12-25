-- Concurrent replica pruners claim disjoint rows. The coverage floor advances in the same statement.
-- name: PruneDispatchTombstones :one
WITH expired AS (
    SELECT x.command_id, x.version FROM dispatch_tombstone x
    WHERE x.deleted_at < statement_timestamp() - sqlc.arg(retention_seconds)::double precision * interval '1 second'
    ORDER BY x.deleted_at, x.version LIMIT sqlc.arg(batch) FOR UPDATE SKIP LOCKED
), removed AS (
    DELETE FROM dispatch_tombstone t USING expired e
    WHERE t.command_id = e.command_id AND t.version = e.version RETURNING t.version, t.session_id
), coverage AS (
    UPDATE dispatch_watch_retention
    SET pruned_through = GREATEST(pruned_through, COALESCE((SELECT max(removed.version) FROM removed), 0))
    WHERE singleton RETURNING pruned_through
)
SELECT (SELECT count(*) FROM removed)::bigint AS removed,
    ARRAY(SELECT DISTINCT removed.session_id::text FROM removed)::text[] AS session_ids
FROM coverage;
