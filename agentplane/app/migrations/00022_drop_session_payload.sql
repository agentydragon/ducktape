-- +goose Up
-- Nothing has read or written payload since 00021; pending_logins holds the pending logins.
ALTER TABLE operator_browser_session DROP COLUMN payload;
