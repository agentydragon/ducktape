-- +goose Up
CREATE TABLE subscription_provider_status (
    subscription_id uuid PRIMARY KEY REFERENCES mailbox_subscription ON DELETE CASCADE,
    provider_spiffe_id text NOT NULL,
    diagnostics bytea NOT NULL
);
