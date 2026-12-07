-- +goose NO TRANSACTION
-- +goose Up
-- A failed concurrent build leaves an invalid index; don't let IF NOT EXISTS
-- mistake it for a completed build on the next startup.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('sampler_process_blocking_cause_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX sampler_process_blocking_cause_idx;
    END IF;
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('sampler_cell_live_conversation_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX sampler_cell_live_conversation_idx;
    END IF;
END
$$;
-- +goose StatementEnd

-- Blocker and live-work lookups scope by conversation. Keep terminal process
-- history out of the index, while preserving ID order for blocker selection.
CREATE INDEX CONCURRENTLY IF NOT EXISTS sampler_process_blocking_cause_idx
    ON sampler_process (conversation_id, id)
    WHERE status NOT IN ('exited', 'exited_unread', 'abandoned');

CREATE INDEX CONCURRENTLY IF NOT EXISTS sampler_cell_live_conversation_idx
    ON sampler_cell (conversation_id, id) INCLUDE (generation)
    WHERE status = 'live';
