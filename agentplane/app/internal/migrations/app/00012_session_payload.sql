-- +goose Up
SET LOCAL lock_timeout = '250ms';
-- Pending login attempts are decoded by Go, never queried as SQL fields.
-- Older writers still assign jsonb, which PostgreSQL casts to json.
ALTER TABLE operator_browser_session ALTER COLUMN payload TYPE json USING payload::json;
