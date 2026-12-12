-- +goose NO TRANSACTION
-- +goose Up
-- A cancelled concurrent build leaves an unusable index. Allow the next startup to retry it.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('ix_github_delivery_payload_expiry') AND NOT indisvalid
    ) THEN
        DROP INDEX ix_github_delivery_payload_expiry;
    END IF;
END
$$;
-- +goose StatementEnd

-- Exclude the old, already-cleared receipts that otherwise precede every batch.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_github_delivery_payload_expiry
    ON github_delivery (received_at, "position") WHERE payload IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS ix_github_delivery_payload_expiry;
