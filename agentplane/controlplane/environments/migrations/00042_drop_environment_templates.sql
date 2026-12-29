-- +goose Up
-- Deploy only after every replica has stopped reading and writing templates.
DROP VIEW template_fields;
DROP TABLE environment_template_create_key;
DROP TABLE environment_template;
ALTER TABLE sandbox_record DROP COLUMN template_uid;
ALTER TABLE environment_spec DROP COLUMN template_name;
