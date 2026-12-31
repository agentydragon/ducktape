-- +goose Up
DROP TRIGGER fill_volume_storage_class ON environment_volume;
DROP FUNCTION fill_volume_storage_class();
ALTER TABLE environment_volume
    DROP CONSTRAINT environment_volume_storage_class_check,
    DROP COLUMN storage_class;
