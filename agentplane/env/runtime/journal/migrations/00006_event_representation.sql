-- +goose Up
-- A NULL kind identifies an entry written by the earlier Runtime. Keep payload
-- for old readers until the operator retires the journals containing old data.
ALTER TABLE event_entry ADD COLUMN kind INTEGER;
ALTER TABLE event_entry ADD COLUMN timestamp_seconds INTEGER;
ALTER TABLE event_entry ADD COLUMN timestamp_nanos INTEGER;
ALTER TABLE event_entry ADD COLUMN metadata BLOB;
ALTER TABLE event_entry ADD COLUMN details BLOB;
