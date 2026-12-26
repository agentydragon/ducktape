-- +goose Up
-- All readers must use template_fields before the first typed-only write.
-- Keep importing spec updates from the previous release during this roll.
ALTER TABLE environment_template ALTER COLUMN spec DROP NOT NULL;
