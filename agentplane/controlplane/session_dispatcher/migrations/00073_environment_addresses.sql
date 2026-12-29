-- +goose Up
-- Rename in place: the same rows, locks, constraints and triggers serve both generations.
ALTER TABLE public.session RENAME TO session_record;
ALTER TABLE public.dispatch RENAME TO dispatch_record;
ALTER TABLE public.session_record RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE public.session_record RENAME COLUMN sandbox_name TO environment_name;
ALTER TABLE public.dispatch_record RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE public.dispatch_record RENAME COLUMN sandbox_name TO environment_name;
ALTER INDEX public.ix_session_sandbox_uid RENAME TO ix_session_environment_uid;
ALTER INDEX public.ix_dispatch_sandbox_uid_state_value RENAME TO ix_dispatch_environment_uid_state_value;
ALTER INDEX public.ix_dispatch_sandbox_name RENAME TO ix_dispatch_environment_name;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.initialize_session_placement() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO session_placement (session_id, environment_name, environment_uid)
    VALUES (NEW.session_id, NEW.environment_name, NEW.environment_uid);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- Keep writable, positionally compatible projections for earlier Dispatchers.
CREATE VIEW public.session AS
SELECT session_id, environment_name AS sandbox_name, environment_uid AS sandbox_uid, spec, setup_script,
       reason, created_at, updated_at, wake_from_incarnation, wake_requested_at, traceparent,
       delivery_blocker, wake_assessment, environment_deleted_at, execution_identity_name,
       execution_identity_uid, creator_identity_name, creator_identity_uid,
       creator_identity_pod_name, creator_identity_pod_uid, version, activity, activity_epoch,
       state_value, closed_at, archived_at, service_spiffe_id, delegated_identity_name,
       delegated_identity_uid, action_request_id, action_execution_id, native_continuation,
       retain_detached_input, creation_spec, harness_store_uid
FROM public.session_record;

CREATE VIEW public.dispatch AS
SELECT "position", command_id, session_id, environment_name AS sandbox_name, environment_uid AS
       sandbox_uid, command, reason, admission, created_at, updated_at, wake_from_incarnation,
       wake_requested_at, traceparent, delivery_blocker, wake_assessment, delivery_attempted,
       actor_identity_name, actor_identity_uid, actor_identity_pod_name, actor_identity_pod_uid,
       version, operation_value, state_value, service_spiffe_id, delegated_identity_name,
       delegated_identity_uid, action_request_id, action_execution_id, receipt_name, receipt_uid
FROM public.dispatch_record;
