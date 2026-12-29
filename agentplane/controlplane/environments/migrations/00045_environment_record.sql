-- +goose Up
ALTER TABLE sandbox_record RENAME TO environment_record;
ALTER TABLE environment_record RENAME CONSTRAINT sandbox_record_pkey TO environment_record_pkey;
ALTER TABLE environment_record RENAME CONSTRAINT sandbox_record_check TO environment_record_check;
ALTER TABLE environment_record RENAME CONSTRAINT sandbox_record_namespace_name_key TO environment_record_namespace_name_key;

-- Existing replicas still write through this name and call nextval directly.
CREATE VIEW sandbox_record AS
SELECT uid, namespace, name, resource_version, acting_identity_uid, acting_identity_name,
       controller_owner, controller_until, backend_proto
FROM environment_record;

-- Bind the sequence by OID so it can be renamed after the old writers retire.
CREATE FUNCTION next_environment_version() RETURNS bigint
LANGUAGE sql VOLATILE RETURN nextval('sandbox_record_version'::regclass);
