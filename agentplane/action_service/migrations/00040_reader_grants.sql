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
    action_decision,
    action_event,
    action_execution,
    action_executor_heartbeat,
    action_request,
    action_service_goose_version,
    mcp_server_linkage
TO agentplane_reader;

-- +goose Down
REVOKE SELECT ON
    action_decision,
    action_event,
    action_execution,
    action_executor_heartbeat,
    action_request,
    action_service_goose_version,
    mcp_server_linkage
FROM agentplane_reader;
