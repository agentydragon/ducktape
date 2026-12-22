-- +goose Up
-- Goose 43 requires the completed inventory scan. Enforce the invariant on
-- subsequent writes without scanning retained History under an exclusive lock.
-- Unknown payloads have no trustworthy decoded size.
ALTER TABLE session_event_block ADD CONSTRAINT session_event_block_metadata_present
    CHECK (block_format IS NOT NULL AND (block_format = 'unknown' OR uncompressed_bytes IS NOT NULL)) NOT VALID;

-- +goose Down
ALTER TABLE session_event_block DROP CONSTRAINT session_event_block_metadata_present;
