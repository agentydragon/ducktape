-- +goose Up
-- Goose 62 required `payload_chunk_content` finished; since Goose 63 nothing reads or writes `text`. The check that
-- `content` is set stays NOT VALID: validating it scans the whole table.
ALTER TABLE session_view_payload_chunk DROP COLUMN text;
