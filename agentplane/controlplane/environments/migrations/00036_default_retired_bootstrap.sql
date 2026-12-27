-- +goose Up
-- Previous writers still supply empty bytes. New writers omit this column
-- so they can keep serving when a later release drops it.
ALTER TABLE environment_spec ALTER COLUMN bootstrap_utf8 SET DEFAULT ''::bytea;
