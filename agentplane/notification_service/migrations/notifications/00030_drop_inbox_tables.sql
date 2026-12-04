-- +goose Up
-- +goose StatementBegin
-- Since 00029 no code reads or writes these tables: the Session Dispatcher owns the mailbox, entries, notices
-- and message history, and a subscription leases its own source work. The previous image does not touch them
-- either, so the roll needs no overlap. This discards whatever the tables still hold (the cutover already
-- discarded old inbox content); it cannot be undone.
DROP TABLE message;
DROP TABLE notice;
DROP TABLE subscription_match;
DROP TABLE entry;
DROP TABLE inbox;
DROP FUNCTION notify_session_inbox_change();
-- +goose StatementEnd
