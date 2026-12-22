-- +goose Up
-- Stop old writers before removing the legacy replay guard. Existing drafts
-- can still be listed and retired; discards only set body to NULL.
ALTER TABLE thread_draft_revision ADD CONSTRAINT draft_current_writer
    CHECK (body IS NULL OR (get_byte(uuid_send(revision_id), 6) >> 4) = 8) NOT VALID;

-- +goose Down
ALTER TABLE thread_draft_revision DROP CONSTRAINT draft_current_writer;
