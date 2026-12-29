-- +goose Up
ALTER TABLE environment_volume ALTER COLUMN pool_uid SET NOT NULL, DROP CONSTRAINT environment_volume_pool_check;
