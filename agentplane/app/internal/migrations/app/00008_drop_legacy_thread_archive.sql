-- +goose Up
-- Dispatcher owns archive state. Restoring this App copy requires a reviewed reconstruction from Dispatcher.
ALTER TABLE thread DROP COLUMN archived;
