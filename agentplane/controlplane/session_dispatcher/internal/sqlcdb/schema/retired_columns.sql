-- CLEANUP(added 2026-12-31): Delete this file in the change whose migration drops these columns, once
--   staging runs a control-plane image built with it.
-- The Dispatcher reads and writes delivery_blocker_kind; migration 00091's trigger keeps these bytes in
-- step for the previous image. sqlc sees them dropped, so generated queries leave them out.
ALTER TABLE dispatch_record DROP COLUMN delivery_blocker;
ALTER TABLE session_record DROP COLUMN delivery_blocker;
