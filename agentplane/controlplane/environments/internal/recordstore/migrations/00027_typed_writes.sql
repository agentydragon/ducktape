-- +goose Up
-- During rollout the preceding version still references object, but reads
-- the typed snapshot whenever details are present.
ALTER TABLE sandbox_record ALTER COLUMN object SET DEFAULT 'null'::json;
