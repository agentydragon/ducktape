-- +goose Up
-- Requests admitted before this migration keep only the JSON snapshot, which nothing reads: they read as unprofiled.
-- CLEANUP(added 2026-12-29): drop action_request.execution_profile and its object check once the Action Service image
--   with this migration is live on staging; older images are then the only writers of that column.
ALTER TABLE action_request ADD COLUMN execution_profile_proto bytea;

COMMENT ON COLUMN action_request.execution_profile_proto IS 'Binary agentplane.action_service.ExecutionProfile snapshot of the authority context admitted for this request; NULL means the Action was unprofiled.';
