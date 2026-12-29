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
    deleted_environment,
    dispatch,
    dispatch_watch_retention,
    dispatcher_session_id,
    historical_session,
    historical_session_watch_version,
    mailbox_content,
    mailbox_delivery,
    mailbox_subscription,
    runner_gateway_dispatcher_goose_version,
    sandbox_activity_watch,
    service_wake_attempt,
    session,
    session_delivery_lease,
    session_mailbox,
    session_watch_version,
    wake_attempt
TO agentplane_reader;

-- +goose Down
REVOKE SELECT ON
    deleted_environment,
    dispatch,
    dispatch_watch_retention,
    dispatcher_session_id,
    historical_session,
    historical_session_watch_version,
    mailbox_content,
    mailbox_delivery,
    mailbox_subscription,
    runner_gateway_dispatcher_goose_version,
    sandbox_activity_watch,
    service_wake_attempt,
    session,
    session_delivery_lease,
    session_mailbox,
    session_watch_version,
    wake_attempt
FROM agentplane_reader;
