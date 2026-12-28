-- +goose Up
-- A serialized agentplane.environments.v1.KubernetesPod; NULL for an Environment created from a template. It is on the
-- parent row because a replica that predates it replaces environment_spec and its children on every write.
ALTER TABLE sandbox_record ADD COLUMN kubernetes_pod_proto bytea;
