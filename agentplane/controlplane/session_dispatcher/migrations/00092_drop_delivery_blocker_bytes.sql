-- +goose Up
-- Every Dispatcher reads and writes delivery_blocker_kind; nothing reads the encoded blocker any more.
DROP TRIGGER sync_delivery_blocker ON dispatch_record;
DROP TRIGGER sync_delivery_blocker ON session_record;
DROP FUNCTION sync_delivery_blocker();
DROP FUNCTION delivery_blocker_of(integer);
DROP FUNCTION delivery_blocker_kind_of(bytea);
ALTER TABLE dispatch_record DROP COLUMN delivery_blocker;
ALTER TABLE session_record DROP COLUMN delivery_blocker;
