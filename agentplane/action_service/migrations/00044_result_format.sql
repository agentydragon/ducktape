-- +goose Up
-- ResultFormat enum number; legacy rows have no recorded format.
ALTER TABLE action_execution ADD COLUMN result_format integer NOT NULL DEFAULT 0;
