-- +goose NO TRANSACTION
-- +goose Up
-- Old receipts keep payload until expiry. Original signed bytes cannot be
-- reconstructed from jsonb, so only new writers populate raw_body.
ALTER TABLE github_delivery ADD COLUMN IF NOT EXISTS raw_body bytea;

-- A cancelled concurrent build leaves an unusable index. Allow the next startup to retry it.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('ix_github_delivery_body_expiry') AND NOT indisvalid
    ) THEN
        DROP INDEX ix_github_delivery_body_expiry;
    END IF;
END
$$;
-- +goose StatementEnd

-- Exclude the old, already-cleared receipts that otherwise precede every batch.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_github_delivery_body_expiry
    ON github_delivery (received_at, "position") WHERE payload IS NOT NULL OR raw_body IS NOT NULL;
