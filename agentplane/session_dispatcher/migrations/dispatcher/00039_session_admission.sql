-- +goose Up
-- A Session's admission is open unless `closed_at` is set. A writer that predates the column neither
-- sets nor reads it, so a roll leaves every Session open and old replicas deliver as before.
ALTER TABLE session ADD COLUMN closed_at timestamp with time zone;

-- +goose Down
ALTER TABLE session DROP COLUMN closed_at;
