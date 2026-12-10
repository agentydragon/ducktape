-- +goose Up
UPDATE sampler_conversation SET environment_context_json = environment_context::json
WHERE environment_context IS NOT NULL AND environment_context_json IS NULL;
