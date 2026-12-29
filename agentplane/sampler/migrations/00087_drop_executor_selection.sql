-- +goose Up
-- Migration 86 retired the executor UID pass that this selection fed.
DROP TABLE sampler_executor_selection;
DROP FUNCTION enqueue_executor_selection();
