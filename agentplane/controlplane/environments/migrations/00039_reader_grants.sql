-- +goose Up
-- CNPG creates this role in a deployment. The service login cannot, so a missing role fails startup
-- there until CNPG has created it. Test logins are superusers and create it here.
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'agentplane_reader') THEN
        CREATE ROLE agentplane_reader NOLOGIN;
    END IF;
EXCEPTION WHEN duplicate_object OR unique_violation THEN
    NULL; -- Another test database's migration created the cluster-wide role first.
END $$;
-- +goose StatementEnd
-- The reader has no default access to this service's own schema.
-- +goose StatementBegin
DO $$ BEGIN
    EXECUTE format('GRANT USAGE ON SCHEMA %I TO agentplane_reader', current_schema());
END $$;
-- +goose StatementEnd
GRANT SELECT ON
    environment_template,
    environment_template_create_key,
    environments_goose_version,
    sandbox_record
TO agentplane_reader;

-- +goose Down
REVOKE SELECT ON
    environment_template,
    environment_template_create_key,
    environments_goose_version,
    sandbox_record
FROM agentplane_reader;
