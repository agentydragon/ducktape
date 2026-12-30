-- CLEANUP(added 2026-12-30): Delete this file in the change whose migration drops these columns, once
--   staging runs a control-plane image built with it.
-- The Dispatcher neither reads nor writes these columns. The database keeps them, nullable, so the
-- previous image keeps working; sqlc sees them dropped, so generated queries leave them out.
ALTER TABLE session_record DROP COLUMN execution_identity_name, DROP COLUMN creator_identity_name,
    DROP COLUMN delegated_identity_name;
ALTER TABLE dispatch_record DROP COLUMN actor_identity_name, DROP COLUMN delegated_identity_name;
