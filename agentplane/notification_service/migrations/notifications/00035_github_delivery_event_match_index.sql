-- +goose NO TRANSACTION
-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('ix_github_delivery_match_event_fanout') AND NOT indisvalid
    ) THEN
        DROP INDEX ix_github_delivery_match_event_fanout;
    END IF;
END
$$;
-- +goose StatementEnd

-- Event-specific fanout can skip other events before walking the ordered position range.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_github_delivery_match_event_fanout
    ON github_delivery (app_id, repository_id, installation_id, event, "position")
    WHERE fact <> 'null'::jsonb;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS ix_github_delivery_match_event_fanout;
