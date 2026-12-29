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
GRANT SELECT ON
    agentplane_app_goose_version,
    draft_replay,
    draft_revision,
    session_command_notice_acknowledgement,
    session_execution_failure_acknowledgement,
    session_metadata
TO agentplane_reader;

-- +goose Down
REVOKE SELECT ON
    agentplane_app_goose_version,
    draft_replay,
    draft_revision,
    session_command_notice_acknowledgement,
    session_execution_failure_acknowledgement,
    session_metadata
FROM agentplane_reader;
