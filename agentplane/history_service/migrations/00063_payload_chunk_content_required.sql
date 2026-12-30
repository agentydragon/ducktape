-- +goose Up
-- Goose 62 finished `payload_chunk_content`, and every writer since Goose 59 sets `content`. NOT VALID trusts that
-- instead of scanning the table under an exclusive lock. Writers leave `text` NULL.
-- CLEANUP(added 2026-12-30): Drop `text` in a data PR once this release is live on staging.
DROP TRIGGER session_view_payload_chunk_content ON session_view_payload_chunk;
DROP FUNCTION session_view_payload_chunk_content();
ALTER TABLE session_view_payload_chunk
    ALTER COLUMN text DROP NOT NULL,
    ADD CONSTRAINT session_view_payload_chunk_content_not_null CHECK (content IS NOT NULL) NOT VALID;
