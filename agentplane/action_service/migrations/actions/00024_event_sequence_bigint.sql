-- +goose Up
-- Store request versions and event sequences in the int64 range the API carries.
ALTER TABLE action_request ALTER COLUMN version TYPE bigint;
ALTER TABLE action_event ALTER COLUMN sequence TYPE bigint;
