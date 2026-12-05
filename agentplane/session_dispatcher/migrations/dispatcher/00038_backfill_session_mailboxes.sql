-- +goose Up
-- Sessions created before 00036 have no mailbox. New Sessions get theirs in their creating
-- transaction, so this runs once; ON CONFLICT covers a Session created between 00036 and now.
INSERT INTO session_mailbox (session_id) SELECT session_id FROM session ON CONFLICT DO NOTHING;

-- +goose Down
-- Mailboxes stay: an empty row is indistinguishable from one a Session created itself.
SELECT 1;
