-- +goose Up
-- Writers omit this column so they can keep serving when a later release drops it.
ALTER TABLE environment_spec ALTER COLUMN template_name SET DEFAULT '';
