-- +goose Up
ALTER TABLE session_record ADD COLUMN options bytea NOT NULL DEFAULT ''::bytea;
