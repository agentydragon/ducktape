-- +goose Up
-- Start empty. Existing Notification Service watches keep their own lifecycle.
CREATE TABLE mailbox_subscription (
    subscription_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id varchar NOT NULL REFERENCES session_mailbox(session_id) ON DELETE CASCADE,
    provider text NOT NULL CHECK (provider <> ''),
    provider_spiffe_id text NOT NULL CHECK (provider_spiffe_id <> ''),
    source_spec bytea NOT NULL CHECK (octet_length(source_spec) > 0),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL,
    cancelled_at timestamptz,
    accepted boolean,
    decision_cursor bigint,
    CHECK (expires_at > created_at),
    CHECK ((accepted IS NULL) = (decision_cursor IS NULL)),
    FOREIGN KEY (session_id, decision_cursor) REFERENCES mailbox_delivery(session_id, cursor)
);
CREATE INDEX mailbox_subscription_session ON mailbox_subscription (session_id);

-- Old Dispatcher replicas can also close or archive a Session during a roll.
-- +goose StatementBegin
CREATE FUNCTION cancel_mailbox_subscriptions() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE mailbox_subscription SET cancelled_at = statement_timestamp()
    WHERE session_id = NEW.session_id AND cancelled_at IS NULL
      AND accepted IS NOT FALSE AND expires_at > statement_timestamp();
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER cancel_mailbox_subscriptions AFTER UPDATE OF closed_at ON session
    FOR EACH ROW WHEN (OLD.closed_at IS NULL AND NEW.closed_at IS NOT NULL)
    EXECUTE FUNCTION cancel_mailbox_subscriptions();
