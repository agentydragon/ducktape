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
    central_sampler_goose_version,
    sampler_cell,
    sampler_command,
    sampler_content,
    sampler_context,
    sampler_conversation,
    sampler_event,
    sampler_event_block,
    sampler_export_checkpoint,
    sampler_intent,
    sampler_intent_source,
    sampler_intent_started_item,
    sampler_interrupt,
    sampler_model_step,
    sampler_notification,
    sampler_process,
    sampler_provider_attempt,
    sampler_request_recipe,
    sampler_session
TO agentplane_reader;

-- +goose Down
REVOKE SELECT ON
    central_sampler_goose_version,
    sampler_cell,
    sampler_command,
    sampler_content,
    sampler_context,
    sampler_conversation,
    sampler_event,
    sampler_event_block,
    sampler_export_checkpoint,
    sampler_intent,
    sampler_intent_source,
    sampler_intent_started_item,
    sampler_interrupt,
    sampler_model_step,
    sampler_notification,
    sampler_process,
    sampler_provider_attempt,
    sampler_request_recipe,
    sampler_session
FROM agentplane_reader;
