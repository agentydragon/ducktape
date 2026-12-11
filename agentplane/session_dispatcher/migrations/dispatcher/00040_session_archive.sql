-- +goose Up
ALTER TABLE session ADD COLUMN archived_at timestamp with time zone;
ALTER TABLE session ADD CONSTRAINT session_archive_requires_closed CHECK (archived_at IS NULL OR closed_at IS NOT NULL);

-- +goose Down
ALTER TABLE session DROP CONSTRAINT session_archive_requires_closed;
ALTER TABLE session DROP COLUMN archived_at;
