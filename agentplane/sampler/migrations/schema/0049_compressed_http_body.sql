-- +goose Up
-- Existing rows remain NULL and are read as uncompressed legacy fragments.
-- New rows record their exact boundary size alongside the compressed payload.
ALTER TABLE sampler_http_body
    ADD COLUMN original_bytes integer CHECK (original_bytes BETWEEN 1 AND 1048576);
