-- +goose NO TRANSACTION
-- +goose Up
-- A failed concurrent build leaves an invalid index; don't let IF NOT EXISTS
-- mistake it for a completed build on the next startup.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('ix_github_delivery_match_fanout') AND NOT indisvalid
    ) THEN
        DROP INDEX ix_github_delivery_match_fanout;
    END IF;
END
$$;
-- +goose StatementEnd

-- Fanout first narrows deliveries by app, repository, and installation, then
-- advances by position. Legacy JSON-null facts are never matchable.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_github_delivery_match_fanout
    ON github_delivery (app_id, repository_id, installation_id, "position")
    WHERE fact <> 'null'::jsonb;
