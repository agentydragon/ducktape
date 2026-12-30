-- +goose Up
-- "end" held NULL while a Session's stream ran and `{}` once it ended cleanly; nothing wrote a failure.
ALTER TABLE session_history_summary ADD COLUMN ended boolean NOT NULL DEFAULT false;
UPDATE session_history_summary SET ended = true WHERE "end" IS NOT NULL;
ALTER TABLE session_history_summary DROP COLUMN "end";
