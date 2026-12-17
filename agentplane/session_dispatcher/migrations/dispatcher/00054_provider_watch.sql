-- +goose Up
-- A provider spans Sessions whose revision allocations can commit in any order.
-- Signal changes transactionally; never use a per-Session cursor across them.
-- +goose StatementBegin
CREATE FUNCTION wake_subscription_provider() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('agentplane_dispatcher_provider', COALESCE(NEW.provider, OLD.provider));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER wake_subscription_provider
    AFTER INSERT OR DELETE OR UPDATE OF accepted, cancelled_at, expires_at, provider_spiffe_id
    ON mailbox_subscription FOR EACH ROW EXECUTE FUNCTION wake_subscription_provider();
