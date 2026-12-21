-- +goose Up
SET LOCAL lock_timeout = '250ms';
-- No table rewrite or index build on startup. Old writers still use payload.
ALTER TABLE github_delivery ADD COLUMN raw_body bytea;
