-- +goose Up
-- Older receipts have no retry history. Give each a full window from migration.
-- A stable default lets PostgreSQL add the column without rewriting the receipts.
ALTER TABLE github_delivery ADD COLUMN last_arrival_at timestamp with time zone NOT NULL DEFAULT statement_timestamp();
ALTER TABLE github_expired_delivery ADD COLUMN last_arrival_at timestamp with time zone NOT NULL DEFAULT statement_timestamp();
CREATE INDEX github_expired_delivery_by_arrival ON github_expired_delivery (last_arrival_at, app_id, delivery_id);
