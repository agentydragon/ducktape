-- +goose Up
-- Zero identifies a legacy host-pinned stream or a non-native writer.
ALTER TABLE session_history ADD COLUMN exporter_generation bigint NOT NULL DEFAULT 0
    CHECK (exporter_generation >= 0);

-- +goose Down
ALTER TABLE session_history DROP COLUMN exporter_generation;
