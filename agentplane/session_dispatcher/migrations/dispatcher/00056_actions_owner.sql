-- +goose Up
-- Install the insert rule before backfilling so even a Dispatcher still
-- running the former binary creates subscriptions with the new assignment.
-- +goose StatementBegin
CREATE FUNCTION route_action_subscription() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.provider_spiffe_id := 'spiffe://agentplane/actions';
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER route_action_subscription BEFORE INSERT ON mailbox_subscription
    FOR EACH ROW WHEN (NEW.provider = 'actions' AND NEW.provider_spiffe_id = 'spiffe://agentplane/notifications')
    EXECUTE FUNCTION route_action_subscription();

UPDATE mailbox_subscription SET provider_spiffe_id = 'spiffe://agentplane/actions'
    WHERE provider = 'actions' AND provider_spiffe_id = 'spiffe://agentplane/notifications';
