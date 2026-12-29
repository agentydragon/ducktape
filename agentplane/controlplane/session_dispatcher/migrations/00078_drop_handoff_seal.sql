-- +goose Up
-- History no longer takes sealed transfers, so a handoff records neither a seal nor its transfer.
ALTER TABLE session_handoff DROP COLUMN seal, DROP COLUMN history_transferred;
