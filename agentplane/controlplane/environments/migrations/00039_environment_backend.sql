-- +goose Up
-- A serialized agentplane.environments.v1.EnvironmentSpec with only its backend set; NULL for an Environment created
-- from a template. It is on the parent row because a replica that predates it replaces environment_spec and its children
-- on every write.
ALTER TABLE sandbox_record ADD COLUMN backend_proto bytea;
