-- +goose Up
-- Requires typed template writes on every replica.
DROP TRIGGER import_template_spec ON environment_template;
DROP FUNCTION import_template_spec();
ALTER TABLE environment_template DROP COLUMN spec;
