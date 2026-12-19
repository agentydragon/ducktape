-- +goose Up
-- The Session Dispatcher owns subscriptions and inboxes. The service creates
-- rows only through Store.Follow, keyed 'dispatcher:' || id, and the previous
-- release does too, so no other row appears during the roll. Every other row
-- was left by the retired legacy CLI path and has no delivery route; in
-- staging, the only deployment, all of them are cancelled.
-- Snapshot, delivery, observation and branch checkpoint rows cascade with their
-- subscription. Source state shared across subscriptions stays for retention.
DELETE FROM subscription WHERE session_id <> 'dispatcher:' || id::text;
