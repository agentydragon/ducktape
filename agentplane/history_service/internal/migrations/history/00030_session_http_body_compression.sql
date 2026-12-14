-- +goose Up
-- Existing rows are uncompressed. Adding a constant default requires no heap rewrite.
ALTER TABLE session_http_body
    ADD COLUMN payload_format text NOT NULL DEFAULT 'identity',
    ADD COLUMN original_bytes integer,
    ADD CONSTRAINT session_http_body_format CHECK (
        (payload_format = 'identity' AND original_bytes IS NULL) OR
        (payload_format = 'zstd' AND original_bytes IS NOT NULL AND original_bytes BETWEEN 1 AND 1048576)
    );
