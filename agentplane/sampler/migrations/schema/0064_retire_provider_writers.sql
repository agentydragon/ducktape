-- +goose Up
-- All serving and rollback writers must use the 0063 tables directly.
SET LOCAL lock_timeout = '250ms';
DROP VIEW sampler_attempt_writer, sampler_budget_writer;
