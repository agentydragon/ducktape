-- +goose Up
ALTER TABLE action_request ADD COLUMN rpc_method text NOT NULL DEFAULT '';
