-- +goose Up
CREATE TABLE action_provider_progress (
    subscription_id uuid PRIMARY KEY,
    request_id uuid NOT NULL REFERENCES action_request(id) ON DELETE CASCADE,
    through_sequence bigint NOT NULL CHECK (through_sequence >= 0),
    expires_at timestamptz NOT NULL
);
CREATE INDEX action_provider_progress_expiry ON action_provider_progress(expires_at);
