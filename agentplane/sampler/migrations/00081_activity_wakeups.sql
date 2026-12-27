-- +goose Up
-- Wake HostSessions on changes to its inputs, independently of the History
-- cursor. Triggers cover writers on both sides of a rolling upgrade. PostgreSQL
-- delivers identical notifications once per commit, including multi-row changes.
-- +goose StatementBegin
CREATE FUNCTION notify_sampler_activity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('central_sampler_activity', '');
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sampler_activity_membership AFTER INSERT OR DELETE ON sampler_session
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();

-- UpdateSession also writes unchanged status columns. Cursor-only publications
-- and saves with the same status should both be silent.
CREATE TRIGGER sampler_activity_status AFTER UPDATE ON sampler_session
    FOR EACH ROW WHEN (
        (OLD.id, OLD.conversation_id, OLD.account_uid, OLD.service_spiffe_id, OLD.active_turn,
         OLD.active_command, OLD.setup_state, OLD.blocked, OLD.blocked_reason)
        IS DISTINCT FROM
        (NEW.id, NEW.conversation_id, NEW.account_uid, NEW.service_spiffe_id, NEW.active_turn,
         NEW.active_command, NEW.setup_state, NEW.blocked, NEW.blocked_reason)
    ) EXECUTE FUNCTION notify_sampler_activity();

CREATE TRIGGER sampler_activity_queue AFTER INSERT OR DELETE OR UPDATE OF outcome, session_id, id ON sampler_command
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();

-- A blocked Session's reported cause can change without a sampler_session
-- write. Cover the inputs of findBlockingCause even during concurrent recovery.
CREATE TRIGGER sampler_activity_pending AFTER UPDATE OF pending_intent_id, pending_intent_kind ON sampler_conversation
    FOR EACH ROW WHEN (
        (OLD.pending_intent_id, OLD.pending_intent_kind) IS DISTINCT FROM (NEW.pending_intent_id, NEW.pending_intent_kind)
    ) EXECUTE FUNCTION notify_sampler_activity();

CREATE TRIGGER sampler_activity_intent AFTER INSERT OR DELETE OR UPDATE OF result_json, effect_kind ON sampler_intent
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_cell AFTER INSERT OR DELETE OR UPDATE OF status ON sampler_cell
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();

-- UpdateProcess writes status even when only buffered output changed.
CREATE TRIGGER sampler_activity_process AFTER INSERT OR DELETE ON sampler_process
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_process_status AFTER UPDATE OF status ON sampler_process
    FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION notify_sampler_activity();
