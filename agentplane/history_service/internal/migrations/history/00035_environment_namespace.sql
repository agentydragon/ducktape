-- +goose Up
-- History no longer writes sandbox_namespace: an environment is named in Agentplane's single
-- environment namespace. Every replica now reads environment_{name,uid}; the History image
-- from migration 00034 still writes sandbox_namespace, so the column stays until the contract
-- step drops it with the mirrored sandbox_{name,uid}.
ALTER TABLE session_history DROP CONSTRAINT history_sandbox_complete;
