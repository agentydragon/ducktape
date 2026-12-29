-- +goose Up
-- The preceding migration and owner constraint guarantee account_uid is
-- empty. The activity trigger must keep ignoring cursor-only publications.
DROP TRIGGER sampler_activity_status ON public.sampler_session;
ALTER TABLE public.sampler_session
    DROP CONSTRAINT sampler_session_owner_kind,
    DROP COLUMN account_uid,
    ADD CONSTRAINT sampler_session_service_owner CHECK (service_spiffe_id LIKE 'spiffe://agentplane/%');

CREATE TRIGGER sampler_activity_status AFTER UPDATE ON public.sampler_session
    FOR EACH ROW WHEN (
        (OLD.id, OLD.conversation_id, OLD.service_spiffe_id, OLD.active_turn,
         OLD.active_command, OLD.setup_state, OLD.blocked, OLD.blocked_reason)
        IS DISTINCT FROM
        (NEW.id, NEW.conversation_id, NEW.service_spiffe_id, NEW.active_turn,
         NEW.active_command, NEW.setup_state, NEW.blocked, NEW.blocked_reason)
    ) EXECUTE FUNCTION notify_sampler_activity();
