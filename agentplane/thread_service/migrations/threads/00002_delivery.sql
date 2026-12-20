-- +goose Up
CREATE TABLE delivery_cursor (
    subscription_id uuid PRIMARY KEY,
    thread_id uuid NOT NULL REFERENCES thread,
    after_change bigint NOT NULL CHECK (after_change > 0)
);
