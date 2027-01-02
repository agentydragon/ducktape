-- +goose Up
ALTER TABLE sampler_conversation DROP COLUMN executor_identity_owned;
