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
    history_service_goose_version,
    session_event,
    session_event_block,
    session_event_removed_range,
    session_event_settled_range,
    session_event_settlement,
    session_fold_pending,
    session_history,
    session_projection_lease,
    session_view_checkpoint,
    session_view_entity,
    session_view_evidence,
    session_history_summary,
    session_view_native_link,
    session_view_payload_chunk,
    session_view_payload_manifest
TO agentplane_reader;

-- +goose Down
REVOKE SELECT ON
    history_service_goose_version,
    session_event,
    session_event_block,
    session_event_removed_range,
    session_event_settled_range,
    session_event_settlement,
    session_fold_pending,
    session_history,
    session_projection_lease,
    session_view_checkpoint,
    session_view_entity,
    session_view_evidence,
    session_history_summary,
    session_view_native_link,
    session_view_payload_chunk,
    session_view_payload_manifest
FROM agentplane_reader;
