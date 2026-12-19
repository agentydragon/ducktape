-- +goose NO TRANSACTION
-- +goose Up
-- The handle snapshot in readExecutionState includes exited_unread handles, which the blocking
-- cause index excludes, so it scanned the whole table. PostgreSQL uses a partial index only when
-- it can prove the query's filter implies the predicate: keep the two filters identical.
-- A cancelled concurrent build leaves an unusable index. Allow the next startup to retry it.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('sampler_process_snapshot_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX sampler_process_snapshot_idx;
    END IF;
END
$$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS sampler_process_snapshot_idx
    ON sampler_process (conversation_id) WHERE status NOT IN ('exited', 'abandoned');
