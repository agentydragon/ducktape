-- +goose Up
-- Pending logins become a binary agentplane.app.session.PendingLogins. A login started before this migration is
-- dropped, and its browser starts it again. Writers stop writing payload; a later migration drops it.
ALTER TABLE operator_browser_session ADD COLUMN pending_logins bytea NOT NULL DEFAULT '';
ALTER TABLE operator_browser_session ALTER COLUMN pending_logins DROP DEFAULT, ALTER COLUMN payload DROP NOT NULL;
