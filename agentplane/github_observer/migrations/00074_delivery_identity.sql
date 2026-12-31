-- +goose Up
-- Only published receipts that have aged out of github_delivery need a separate identity.
CREATE TABLE github_expired_delivery (
    app_id bigint NOT NULL,
    delivery_id uuid NOT NULL,
    digest bytea NOT NULL,
    PRIMARY KEY (app_id, delivery_id)
);
