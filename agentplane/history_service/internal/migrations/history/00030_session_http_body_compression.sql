-- +goose Up
ALTER TABLE session_http_body
    ADD COLUMN original_bytes integer
    CONSTRAINT session_http_body_original_bytes_range
    CHECK (original_bytes IS NULL OR original_bytes BETWEEN 1 AND 1048576);
