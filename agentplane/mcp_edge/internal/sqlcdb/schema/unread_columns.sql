-- Read by sqlc only, after the migrations: columns this binary must not select, so a migration can drop them.
-- CLEANUP(added 2026-12-30): delete this file and add the migration that drops
--   external_connection.identity_binding_required once every serving MCP edge replica has an image built with this
--   file. Images without it list the column in every `SELECT *`, so an earlier drop breaks them during the roll.
ALTER TABLE external_connection DROP COLUMN identity_binding_required;
