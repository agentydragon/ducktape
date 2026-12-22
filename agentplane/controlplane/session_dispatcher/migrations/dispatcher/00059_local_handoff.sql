-- +goose Up
-- New handoffs carry no History seal. Existing reservations keep the
-- original transfer requirement, including across uncertain replies.
ALTER TABLE session_handoff ALTER COLUMN seal DROP NOT NULL;
