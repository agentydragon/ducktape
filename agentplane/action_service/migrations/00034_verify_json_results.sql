-- +goose Up
ALTER TABLE action_execution VALIDATE CONSTRAINT action_execution_json_only;
