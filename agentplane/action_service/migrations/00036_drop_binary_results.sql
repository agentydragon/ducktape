-- +goose Up
-- Goose 34 validated that result_proto is NULL on every row. Its check
-- constraint has also rejected binary writes since then.
ALTER TABLE action_execution DROP COLUMN result_field, DROP COLUMN result_proto;
