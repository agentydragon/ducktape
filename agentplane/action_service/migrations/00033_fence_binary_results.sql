-- +goose Up
ALTER TABLE action_execution ADD CONSTRAINT action_execution_json_only CHECK (result_proto IS NULL) NOT VALID;
