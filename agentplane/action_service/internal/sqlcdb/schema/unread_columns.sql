-- Read by sqlc only, after the migrations: columns this binary must not select, so a migration can drop them.
-- CLEANUP(added 2026-12-30): delete this file and add the migration that drops action_request.execution_profile
--   (and its object check) once every serving Actions replica has an image built with this file. Images without it
--   list the column in every `SELECT *`, so an earlier drop breaks them during the roll.
ALTER TABLE action_request DROP COLUMN execution_profile;
