-- +goose Up
-- Revision allocation is ordered by the existing per-Session admission lock.
-- A watch cursor is only meaningful within that Session.
CREATE SEQUENCE mailbox_subscription_revision;
ALTER TABLE mailbox_subscription
    ADD COLUMN creation_key text CHECK (length(creation_key) BETWEEN 1 AND 200),
    ADD COLUMN lifetime_days integer CHECK (lifetime_days BETWEEN 1 AND 30),
    ADD COLUMN revision bigint NOT NULL DEFAULT nextval('mailbox_subscription_revision'),
    ADD CHECK ((creation_key IS NULL) = (lifetime_days IS NULL)),
    ADD UNIQUE (session_id, creation_key),
    ADD UNIQUE (session_id, revision);
ALTER SEQUENCE mailbox_subscription_revision OWNED BY mailbox_subscription.revision;

-- Cover decisions and the close trigger, including writes by older replicas.
-- +goose StatementBegin
CREATE FUNCTION mailbox_subscription_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        NEW.revision := nextval('mailbox_subscription_revision');
    END IF;
    PERFORM pg_notify('agentplane_dispatcher_mailbox', NEW.session_id);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mailbox_subscription_changed BEFORE INSERT OR UPDATE ON mailbox_subscription
    FOR EACH ROW EXECUTE FUNCTION mailbox_subscription_changed();
