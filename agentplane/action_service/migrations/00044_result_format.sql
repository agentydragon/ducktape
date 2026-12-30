-- +goose Up
-- NULL for legacy executions whose result format is unknown.
ALTER TABLE action_execution ADD COLUMN mcp_result boolean;
