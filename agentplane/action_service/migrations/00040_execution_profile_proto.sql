-- +goose Up
-- Requests admitted before this migration keep only the JSON snapshot, which nothing reads: they read as unprofiled.
ALTER TABLE action_request ADD COLUMN execution_profile_proto bytea;

COMMENT ON COLUMN action_request.execution_profile_proto IS 'Binary agentplane.action_service.ExecutionProfile snapshot of the authority context admitted for this request; NULL means the Action was unprofiled.';
