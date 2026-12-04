-- +goose Up
-- One row per named background job that at most one replica runs at a time (postgres/lease, an owned table).
CREATE TABLE singleton_lease (
    name text PRIMARY KEY CHECK (name <> ''),
    holder uuid NOT NULL,
    expires_at timestamptz NOT NULL
);
