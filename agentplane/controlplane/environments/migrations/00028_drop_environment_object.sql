-- +goose Up
-- Deploy only after all readers and writers have reached the typed-only release.
DROP TRIGGER invalidate_environment_spec ON sandbox_record;
DROP FUNCTION invalidate_environment_spec();
ALTER TABLE sandbox_record DROP COLUMN object;
