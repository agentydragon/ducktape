-- CLEANUP(added 2026-12-29): Delete in the change whose migration drops these columns, once staging
--   runs an image built with this file (the previous image still selects them).
-- The Dispatcher neither reads nor writes these columns. The database keeps them, nullable, so the
-- previous image keeps working; sqlc sees them dropped, so generated queries leave them out.
ALTER TABLE session_record DROP COLUMN environment_name;
ALTER TABLE session_placement DROP COLUMN environment_name;
ALTER TABLE session_handoff DROP COLUMN destination_name;
ALTER TABLE dispatch_record DROP COLUMN environment_name, DROP COLUMN receipt_name;
