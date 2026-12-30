-- +goose Up
-- History records the Environment by UID only.
ALTER TABLE session_history DROP COLUMN environment_name;
